package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/fqix/theseus/internal/service"
)

// mainWindow is the app window, which closes to the tray: Theseus keeps running,
// with its port forwards, terminals and kubeconfig sync.
type mainWindow struct {
	win    *application.WebviewWindow
	hidden atomic.Bool // closed to the tray

	updateTray func(clicked bool) // shows the current state in the tray's menu
}

// setupTray adds the tray icon and makes closing win hide it. Where the
// desktop shows no tray icons, closing the window still quits Theseus; while
// transfers run, it stays open until the user has agreed (see confirmQuit).
func setupTray(app *application.App, win *application.WebviewWindow, transfers func() int, dev *service.DevService) *mainWindow {
	m := &mainWindow{win: win}
	tray := app.SystemTray.New()
	tray.SetTooltip("Theseus")
	tray.SetMenu(m.trayMenu(app, dev))
	setTrayIcon(tray)
	last := service.SummarizeDev(dev)
	var mu sync.Mutex
	m.updateTray = func(clicked bool) {
		go func() { // the menu needs the main thread, which may be waiting for dev while quitting
			mu.Lock()
			defer mu.Unlock()
			now := service.SummarizeDev(dev)
			// counts change all the time; a click has changed the check mark of what was clicked
			if reflect.DeepEqual(now, last) && !clicked {
				return
			}
			last = now
			tray.SetMenu(m.trayMenu(app, dev))
			if runtime.GOOS == "darwin" {
				// while it is connected, every program on the computer reaches the cluster
				label := now.Network
				if n := len(now.Sent); n > 0 {
					label = strings.TrimSpace(fmt.Sprintf("%s %d", label, n))
				}
				tray.SetLabel(label)
			}
		}()
	}
	service.WatchDev(dev, func() { m.updateTray(false) })
	if runtime.GOOS != "darwin" {
		// a click opens the app and a right click the menu; on macOS both open the menu
		tray.OnClick(m.show)
	}

	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if !trayAvailable() {
			if transfers() > 0 {
				e.Cancel()
				go app.Quit() // asks; not from this hook, which the window waits for
			}
			return
		}
		e.Cancel()
		m.hide()
	})
	// shown in some other way, e.g. by a click on the Dock icon
	win.OnWindowEvent(events.Common.WindowFocus, func(*application.WindowEvent) { m.hidden.Store(false) })
	return m
}

// trayMenu is the tray's menu: the cluster networks to connect, what is sent
// to this computer, and the app itself.
func (m *mainWindow) trayMenu(app *application.App, dev *service.DevService) *application.Menu {
	menu := app.NewMenu()
	// shows the window if it does not work, where the panel says why
	try := func(f func() error) {
		go func() {
			if err := f(); err != nil {
				m.show()
				app.Dialog.Error().SetTitle("Theseus").SetMessage(err.Error()).Show()
			}
		}()
	}
	sum := service.SummarizeDev(dev)
	if len(sum.Clusters) > 0 {
		menu.Add("Cluster network").SetEnabled(false)
		for _, c := range sum.Clusters {
			menu.AddCheckbox(c.Name, c.Connected).OnClick(func(*application.Context) {
				if c.Connected {
					m.updateTray(true)
					return
				}
				try(func() error {
					defer m.updateTray(true)
					return service.SwitchDevNetwork(context.Background(), dev, c.ID)
				})
			})
		}
		if sum.Network != "" {
			menu.Add("Disconnect").OnClick(func(*application.Context) { go dev.Stop() })
		}
		menu.AddSeparator()
	}
	if len(sum.Sent) > 0 {
		menu.Add("Sent to this computer").SetEnabled(false)
		for _, s := range sum.Sent {
			menu.Add(s).SetEnabled(false)
		}
		menu.Add("Stop all and restore").OnClick(func(*application.Context) { try(dev.StopIntercepts) })
		menu.AddSeparator()
	}
	menu.Add("Open Theseus").OnClick(func(*application.Context) { m.show() })
	menu.AddSeparator()
	menu.Add("Quit Theseus").OnClick(func(*application.Context) { app.Quit() })
	return menu
}

func (m *mainWindow) show() {
	m.hidden.Store(false)
	m.win.UnMinimise()
	m.win.Show()
	m.win.Focus()
}

// showIfHidden brings the window back from the tray, for something that needs
// the user's answer.
func (m *mainWindow) showIfHidden() {
	if m.hidden.Load() {
		m.show()
	}
}

func (m *mainWindow) hide() {
	if runtime.GOOS == "darwin" && m.win.IsFullscreen() {
		// hiding a full screen window leaves its empty space on screen
		var off func()
		off = m.win.OnWindowEvent(events.Mac.WindowDidExitFullScreen, func(*application.WindowEvent) {
			off()
			m.hidden.Store(true)
			m.win.Hide()
		})
		m.win.UnFullscreen()
		return
	}
	m.hidden.Store(true)
	m.win.Hide()
}

// singleInstance makes starting Theseus again show the running one, which may be
// hidden in the tray, instead of running a second copy on the same data
// directory. macOS does this itself for an .app. Development builds may run
// next to an installed Theseus. onStart gets the version that was started: after a
// package upgrade, the one still running is older.
func singleInstance(dir string, onStart func(started string)) *application.SingleInstanceOptions {
	if runtime.GOOS == "darwin" || version == "dev" || !singleInstanceAvailable() {
		return nil
	}
	return &application.SingleInstanceOptions{
		UniqueID:       instanceID(dir),
		AdditionalData: map[string]string{"version": version},
		OnSecondInstanceLaunch: func(d application.SecondInstanceData) {
			onStart(d.AdditionalData["version"])
		},
	}
}

func otherVersionMessage(started string) string {
	return fmt.Sprintf("Theseus %s is still running. To use Theseus %s, quit Theseus from its tray icon and start it again.", version, started)
}

// instanceID names the instance that uses a data directory. It is also a D-Bus
// name, whose elements must not start with a digit.
func instanceID(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return "io.github.fqix.theseus.d" + hex.EncodeToString(sum[:8])
}
