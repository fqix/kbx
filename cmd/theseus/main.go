// Theseus is the desktop app: it manages cluster connections and the theseus-mcp
// permissions.
//
// When ssh runs this binary as SSH_ASKPASS, it acts as the askpass client
// instead and forwards the prompt to the running GUI (see internal/askpass).
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/endpoint"

	"github.com/fqix/theseus"
	"github.com/fqix/theseus/internal/askpass"
	"github.com/fqix/theseus/internal/remote"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
	"github.com/fqix/theseus/internal/update"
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
	application.RegisterEvent[service.DevNetworkEvent](service.EventDevNetwork)
	application.RegisterEvent[service.InterceptsEvent](service.EventIntercepts)
	application.RegisterEvent[service.TransfersEvent](service.EventTransfers)
	application.RegisterEvent[service.ConnectionsEvent](service.EventConnections)
	application.RegisterEvent[service.PluginProgressEvent](service.EventPluginProgress)
	application.RegisterEvent[service.UpdateEvent](service.EventUpdate)
	application.RegisterEvent[service.ChatEvent](service.EventChat)
}

func main() {
	// An update restarts Theseus through a helper copy of this executable; it
	// must swap the app before anything else runs (no keyring access).
	updater.HandleHelperMode()
	if askpass.ClientMode() {
		os.Exit(askpass.RunClient(os.Args[1:], os.Stdout, os.Stderr))
	}
	if err := newRootCommand(os.Args[1:], run).Execute(); err != nil {
		os.Exit(1)
	}
}

func run(dir string) error {
	logger := log.New(os.Stderr, "theseus: ", log.LstdFlags)
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate Theseus executable: %w", err)
	}
	// before anything else, also the keyring: a copy that cannot show its interface does nothing
	if err := checkSandbox(exe); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}

	// The GUI creates the master key on first start; if the keyring is
	// unavailable the app still runs, without theseus-held credentials.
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
		Reveal:     func(path string) error { return app.Env.OpenFileManager(path, true) },
		RunCommand: runCommand,
	})

	browse := service.NewBrowseService(core)
	devSvc := service.NewDevService(core, browse)
	appSvc := service.NewAppService(core)
	mcpSvc := service.NewMCPService(core)
	updSvc := service.NewUpdateService(core)
	transfers := func() int { return service.RunningTransfers(browse) }
	service.HoldUpdates(updSvc, transfers)
	go service.RunKubeconfigSync(context.Background(), appSvc)
	go func() {
		// after an update: bring the installed theseus-mcp along
		if err := service.RefreshInstalledMCP(mcpSvc); err != nil {
			logger.Printf("update theseus-mcp: %v", err)
		}
	}()

	app = application.New(application.Options{
		Name:        "Theseus",
		Description: "Kubernetes connections and MCP access",
		Services: []application.Service{
			application.NewService(service.NewConnectionService(core)),
			application.NewService(browse),
			application.NewService(devSvc),
			application.NewService(mcpSvc),
			application.NewService(appSvc),
			application.NewService(service.NewPluginService(core, browse)),
			application.NewService(service.NewChatService(core, browse)),
			application.NewService(service.NewAskpassService(broker)),
			application.NewService(updSvc),
		},
		Icon:   appIcon,
		Assets: application.AssetOptions{Handler: application.AssetFileServerFS(theseus.FrontendAssets())},
		// closing the window hides it in the tray (see setupTray)
		Mac: application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: false},
		ShouldQuit: confirmQuit(transfers, func(message string, quit func()) {
			d := app.Dialog.Question().SetTitle("Quit Theseus?").SetMessage(message)
			d.AddButton("Quit").OnClick(func() {
				quit()
				go app.Quit() // not from the dialog's own callback, which quitting waits for
			})
			d.AddButton("Keep running").SetAsDefault().SetAsCancel()
			d.Show()
		}),
		SingleInstance: singleInstance(dir, func(started string) {
			if win == nil { // still starting, and about to show
				return
			}
			win.show()
			if started != version {
				app.Dialog.Info().SetTitle("Restart Theseus to update").SetMessage(otherVersionMessage(started)).Show()
			}
		}),
	})
	win = setupTray(app, app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "Theseus",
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
	}), transfers, devSvc)
	setDockIcon(app)
	service.CheckPendingUpdate(updSvc, dir)
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		service.RemoveReplaced(real)
	}
	setupUpdates(app, updSvc, bundle, logger)
	return app.Run()
}

// confirmQuit returns the hook that decides whether Theseus may quit: while files
// are being transferred it asks first. ask shows the question and calls quit
// if the user agrees; Theseus then quits without asking again.
func confirmQuit(running func() int, ask func(message string, quit func())) func() bool {
	var agreed atomic.Bool
	return func() bool {
		n := running()
		if n == 0 || agreed.Load() {
			return true
		}
		what := "A file transfer is"
		if n > 1 {
			what = fmt.Sprintf("%d file transfers are", n)
		}
		ask(what+" still running. Quitting cancels them; they cannot be resumed later.", func() { agreed.Store(true) })
		return false
	}
}

// setupUpdates configures the Wails updater with the signed release feed.
// Development builds, builds without a signing key and copies installed by a
// package manager do not update.
func setupUpdates(app *application.App, svc *service.UpdateService, bundle string, logger *log.Logger) {
	pub := update.PublicKey()
	switch {
	case packageManager(bundle) != "":
		service.AttachUpdater(svc, nil, nil, "installed from a "+packageManager(bundle)+" package: update Theseus with your package manager")
		return
	case !update.IsRelease(version):
		service.AttachUpdater(svc, nil, nil, "development build")
		return
	case pub == nil:
		service.AttachUpdater(svc, nil, nil, "this build has no update signing key")
		return
	}
	// the feed's own client gives up after 30 seconds, also on the download of
	// the update: too soon for tens of megabytes on a slow connection
	feed, err := endpoint.New(endpoint.Config{URL: update.DefaultURL, HTTPClient: &http.Client{Timeout: 30 * time.Minute}})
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
	go func() {
		// after an update by Theseus up to v0.11.0, which leaves theseus-tun out;
		// not by itself for who turned the daily check off: the panel has a button
		if !svc.Status().AutoCheck {
			return
		}
		if err := svc.CompleteFiles(); err != nil {
			logger.Printf("complete the programs next to Theseus: %v", err)
		}
	}()
}

// packagedByFile marks a copy installed from a .deb or .rpm: it holds the
// package format. The package manager owns those files, so Theseus must not
// replace them itself.
const packagedByFile = "packaged-by"

// packageManager returns the package format that installed Theseus, or "".
func packageManager(bundle string) string {
	b, err := os.ReadFile(filepath.Join(bundle, packagedByFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// bundleDir is where a packaged app keeps theseus-mcp:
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
