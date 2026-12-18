// kbx is the desktop app: it manages cluster connections and the kbx-mcp
// permissions.
//
// When ssh runs this binary as SSH_ASKPASS, it acts as the askpass client
// instead and forwards the prompt to the running GUI (see internal/askpass).
//
// Environment:
//
//	KBX_DATA_DIR       kbx data directory (default: os.UserConfigDir()/kbx)
//	KBX_AGENT_DIR      directory of kbx-agent packages for remote modes (default: ~/.kbx/agent)
//	KBX_AGENT_VERSION  agent version to deploy (default: the kbx version)
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/endpoint"

	"github.com/fqix/kbx"
	"github.com/fqix/kbx/internal/askpass"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/service"
	"github.com/fqix/kbx/internal/store"
	"github.com/fqix/kbx/internal/update"
)

var version = "dev"

func init() {
	// Registered so the binding generator emits typed events for the frontend.
	application.RegisterEvent[service.ProgressEvent](service.EventProgress)
	application.RegisterEvent[service.AskpassEvent](service.EventAskpass)
	application.RegisterEvent[service.ChangedEvent](service.EventChanged)
	application.RegisterEvent[service.LogEvent](service.EventLog)
	application.RegisterEvent[service.TermEvent](service.EventTerm)
	application.RegisterEvent[service.ForwardsEvent](service.EventForwards)
	application.RegisterEvent[service.ConnectionsEvent](service.EventConnections)
	application.RegisterEvent[service.PluginProgressEvent](service.EventPluginProgress)
	application.RegisterEvent[service.UpdateEvent](service.EventUpdate)
	application.RegisterEvent[service.ChatEvent](service.EventChat)
}

func main() {
	// An update restarts kbx through a helper copy of this executable; it
	// must swap the app before anything else runs (no keyring access).
	updater.HandleHelperMode()
	if askpass.ClientMode() {
		os.Exit(askpass.RunClient(os.Args[1:], os.Stdout, os.Stderr))
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	logger := log.New(os.Stderr, "kbx: ", log.LstdFlags)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir, err := store.DefaultDir()
	if err != nil {
		return err
	}

	// The GUI creates the master key on first start; if the keyring is
	// unavailable the app still runs, without kbx-held credentials.
	var st *store.Store
	key, secretsErr := secret.LoadOrCreateMasterKey(secret.SystemKeyStore())
	if secretsErr == nil {
		c, err := secret.NewCipher(key)
		if err != nil {
			return err
		}
		st = store.New(dir, c)
	} else {
		logger.Printf("credentials unavailable: %v", secretsErr)
		st = store.New(dir, nil)
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate kbx executable: %w", err)
	}
	bundle := bundleDir(exe)
	var app *application.App
	var win *mainWindow
	broker := askpass.NewBroker(func(id string, req askpass.Request) {
		win.showIfHidden()
		app.Event.Emit(service.EventAskpass, service.AskpassEvent{ID: id, Prompt: req.Prompt, Kind: req.Kind})
	})
	ask, err := askpass.NewServer(exe, broker.Handle)
	if err != nil {
		return err
	}
	defer ask.Close()

	core := service.NewCore(service.Options{
		Store:       st,
		SecretsErr:  secretsErr,
		Dist:        loadDist(home, bundle, logger),
		LauncherEnv: ask.Env(),
		Version:     version,
		Home:        home,
		BundleDir:   bundle,
		Emit:        func(name string, data any) { app.Event.Emit(name, data) },
		PickFile: func(title, dir string) (string, error) {
			return app.Dialog.OpenFile().SetTitle(title).SetDirectory(dir).PromptForSingleSelection()
		},
		PickFolder: func(title string) (string, error) {
			return app.Dialog.OpenFile().SetTitle(title).CanChooseDirectories(true).CanChooseFiles(false).PromptForSingleSelection()
		},
		SaveFile: func(title, name string) (string, error) {
			return app.Dialog.SaveFile().SetMessage(title).SetFilename(name).CanCreateDirectories(true).PromptForSingleSelection()
		},
		RunCommand: runCommand,
	})

	browse := service.NewBrowseService(core)
	appSvc := service.NewAppService(core)
	mcpSvc := service.NewMCPService(core)
	updSvc := service.NewUpdateService(core)
	go service.RunKubeconfigSync(context.Background(), appSvc)
	go func() {
		// after an update: bring the installed kbx-mcp and agent packages along
		if os.Getenv("KBX_AGENT_VERSION") == "" { // packages of another version were asked for
			service.CleanOldAgentPackages(runtime.GOOS, bundle, version)
		}
		if err := service.RefreshInstalledMCP(mcpSvc); err != nil {
			logger.Printf("update kbx-mcp: %v", err)
		}
	}()

	app = application.New(application.Options{
		Name:        "KBX",
		Description: "Kubernetes connections and MCP access",
		Services: []application.Service{
			application.NewService(service.NewConnectionService(core)),
			application.NewService(service.NewRemoteService(core)),
			application.NewService(browse),
			application.NewService(mcpSvc),
			application.NewService(appSvc),
			application.NewService(service.NewPluginService(core, browse)),
			application.NewService(service.NewChatService(core, browse)),
			application.NewService(service.NewAskpassService(broker)),
			application.NewService(updSvc),
		},
		Icon:   appIcon,
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(kbx.FrontendAssets())},
		// closing the window hides it in the tray (see setupTray)
		Mac: application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		SingleInstance: singleInstance(dir, func(started string) {
			if win == nil { // still starting, and about to show
				return
			}
			win.show()
			if started != version {
				app.Dialog.Info().SetTitle("Restart KBX to update").SetMessage(otherVersionMessage(started)).Show()
			}
		}),
	})
	win = setupTray(app, app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "KBX",
		Width:     1200,
		Height:    780,
		MinWidth:  900,
		MinHeight: 600,
		URL:       "/",
		// macOS: hide the title bar; the app toolbar takes its place (as in DBX)
		Mac: application.MacWindow{
			TitleBar:                application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight: 40,
		},
	}))
	setDockIcon(app)
	service.CheckPendingUpdate(updSvc, dir)
	setupUpdates(app, updSvc, bundle, logger)
	return app.Run()
}

// setupUpdates configures the Wails updater with the signed release feed.
// Development builds, builds without a signing key and copies installed by a
// package manager do not update.
func setupUpdates(app *application.App, svc *service.UpdateService, bundle string, logger *log.Logger) {
	pub := update.PublicKey()
	switch {
	case packageManager(bundle) != "":
		service.AttachUpdater(svc, nil, nil, "installed from a "+packageManager(bundle)+" package: update kbx with your package manager")
		return
	case !releaseVersionRE.MatchString(version):
		service.AttachUpdater(svc, nil, nil, "development build")
		return
	case pub == nil:
		service.AttachUpdater(svc, nil, nil, "this build has no update signing key")
		return
	}
	feed, err := endpoint.New(endpoint.Config{URL: update.DefaultURL})
	if err == nil {
		err = app.Updater.Init(updater.Config{
			CurrentVersion: version,
			Providers:      []updater.Provider{feed},
			PublicKey:      pub,
			Window:         updater.WindowNone,
		})
	}
	if err != nil {
		logger.Printf("updates unavailable: %v", err)
		service.AttachUpdater(svc, nil, nil, err.Error())
		return
	}
	service.AttachUpdater(svc, app.Updater, pub, "")
	app.Event.On(updater.EventDownloadProgress, func(e *application.CustomEvent) {
		if p, ok := e.Data.(updater.Progress); ok {
			service.UpdateProgress(svc, p)
		}
	})
	go service.RunUpdateChecks(context.Background(), svc)
}

// packagedByFile marks a copy installed from a .deb or .rpm: it holds the
// package format. The package manager owns those files, so kbx must not
// replace them itself.
const packagedByFile = "packaged-by"

// packageManager returns the package format that installed kbx, or "".
func packageManager(bundle string) string {
	b, err := os.ReadFile(filepath.Join(bundle, packagedByFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// releaseVersionRE matches the versions releases are tagged with.
var releaseVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$`)

// bundleDir is where a packaged app keeps kbx-mcp and the agent packages:
// Contents/Resources in a macOS .app, next to the executable elsewhere.
func bundleDir(exe string) string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
		return filepath.Join(filepath.Dir(dir), "Resources")
	}
	return dir
}

// loadDist finds the agent packages for remote modes: KBX_AGENT_DIR, the
// packages shipped with the app, or ~/.kbx/agent.
func loadDist(home, bundle string, logger *log.Logger) *remote.Dist {
	ver := os.Getenv("KBX_AGENT_VERSION")
	if ver == "" {
		ver = version
	}
	dir := os.Getenv("KBX_AGENT_DIR")
	if dir == "" {
		dir = filepath.Join(bundle, "agent")
		if _, err := os.Stat(dir); err != nil {
			dir = filepath.Join(home, ".kbx", "agent")
		}
	}
	d, err := remote.LoadDist(ver, remote.ReleaseURLBase(ver), dir)
	if err != nil {
		logger.Printf("remote modes unavailable: %v", err)
		return nil
	}
	return d
}

func runCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	remote.HideWindow(cmd)
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return out, fmt.Errorf("%w: %s", err, ee.Stderr)
	}
	return out, err
}
