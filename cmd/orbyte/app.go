package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yashsrivastavv/orbyte/internal/client"
	"github.com/yashsrivastavv/orbyte/internal/config"
	"github.com/yashsrivastavv/orbyte/internal/sys"
	"github.com/yashsrivastavv/orbyte/internal/ui"
)

// appBrowsers are Chromium-family browsers whose --app mode gives the board a
// window of its own (no tabs or address bar), first found wins.
var appBrowsers = []string{
	"google-chrome", "google-chrome-stable", "chromium", "chromium-browser",
	"brave-browser", "microsoft-edge", "microsoft-edge-stable", "vivaldi",
}

// runApp opens Orbyte as a desktop app: it starts the daemon if it is not
// running (through the user's login shell, so tokens set in ~/.zshrc or
// ~/.bashrc reach it), then opens the board. On macOS that is Orbyte.app when
// installed; on Linux a Chromium-family browser in app mode, in a profile of
// its own so the window groups under Orbyte's icon; else the default browser.
func runApp(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	browser := fs.String("browser", "", "browser to open the app window with (default: the first Chromium-family browser found)")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	dropStaleLauncher()
	url := "http://" + cfg.Addr + "/"
	if runtime.GOOS == "darwin" {
		for _, app := range []string{"/Applications/Orbyte.app", filepath.Join(os.Getenv("HOME"), "Applications", "Orbyte.app"),
			"/Applications/ORBYTE.app", filepath.Join(os.Getenv("HOME"), "Applications", "ORBYTE.app")} { // older installs
			if _, err := os.Stat(app); err == nil {
				return exec.Command("open", app).Start() // the app starts the daemon itself
			}
		}
	}
	if err := ensureDaemon(cfg); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", url).Start()
	}
	if runtime.GOOS == "windows" {
		return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url).Start()
	}
	// The .deb's own window (GTK + WebKitGTK), unless a browser was asked for.
	if *browser == "" {
		if w := windowHelper(); w != "" {
			cmd := exec.Command(w, url)
			cmd.SysProcAttr = sys.Detached()
			if err := cmd.Start(); err == nil {
				// If it fails at once (GTK or WebKit missing), fall back below.
				done := make(chan error, 1)
				go func() { done <- cmd.Wait() }()
				select {
				case err := <-done:
					if err == nil {
						return nil // handed over to a window that was already open
					}
					fmt.Fprintln(os.Stderr, "Orbyte's window could not start:", err)
				case <-time.After(3 * time.Second):
					return nil // the window is up
				}
			}
		}
	}
	bin := *browser
	if bin == "" {
		for _, b := range appBrowsers {
			if p, err := exec.LookPath(b); err == nil {
				bin = p
				break
			}
		}
	}
	if bin == "" {
		if err := exec.Command("xdg-open", url).Start(); err != nil {
			fmt.Println("Open", url, "in your browser")
			return nil
		}
		fmt.Println("Opened", url, "in your browser. For Orbyte's own window, install the .deb package from getorbyte.dev (or Chromium or Chrome).")
		return nil
	}
	profile := filepath.Join(cfg.DataDir, "app-window")
	cmd := exec.Command(bin, "--app="+url, "--class=Orbyte", "--name=Orbyte",
		"--user-data-dir="+profile, "--window-size=1440,900", "--no-first-run", "--no-default-browser-check")
	cmd.SysProcAttr = sys.Detached()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open %s: %w", filepath.Base(bin), err)
	}
	return nil
}

// ensureDaemon starts `orbyte start` in the background when nothing answers
// on the daemon's address, and waits for it.
func ensureDaemon(cfg config.Config) error {
	c := client.New(cfg.Addr, 2*time.Second)
	if _, err := c.Health(context.Background()); err == nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	logPath := filepath.Join(cfg.DataDir, "app-daemon.log")
	// -i loads ~/.zshrc or ~/.bashrc, where people export their tokens.
	line := fmt.Sprintf("exec %s start >> %s 2>&1", shellQuote(exe), shellQuote(logPath))
	cmd := exec.Command(shell, "-lic", line)
	if runtime.GOOS == "windows" {
		log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer log.Close()
		cmd = exec.Command(exe, "start")
		cmd.Stdout, cmd.Stderr = log, log
	}
	cmd.SysProcAttr = sys.Detached()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the daemon: %w", err)
	}
	go cmd.Wait() //nolint:errcheck // detached; its log is the record
	for i := 0; i < 40; i++ {
		time.Sleep(250 * time.Millisecond)
		if _, err := c.Health(context.Background()); err == nil {
			return nil
		}
	}
	return errors.New("the daemon did not start; see " + logPath)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// runInstallApp adds Orbyte to the Linux app menu (and dock): a desktop
// entry that runs `orbyte app`, and the icon. --autostart also opens it at
// login. --remove takes them out again.
func runInstallApp(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("install-app", flag.ContinueOnError)
	autostart := fs.Bool("autostart", false, "also start Orbyte when you log in")
	remove := fs.Bool("remove", false, "remove Orbyte from the app menu")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return usageError{"install-app is for Linux; on macOS build the app with desktop/macos/build.sh"}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(home, ".local", "share")
	}
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		configHome = filepath.Join(home, ".config")
	}
	entry := filepath.Join(dataHome, "applications", "orbyte.desktop")
	icon := filepath.Join(dataHome, "icons", "hicolor", "scalable", "apps", "orbyte.svg")
	auto := filepath.Join(configHome, "autostart", "orbyte.desktop")
	if *remove {
		for _, p := range []string{entry, icon, auto} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		fmt.Println("Removed Orbyte from the app menu.")
		return nil
	}
	if _, err := os.Stat(systemLauncher); err == nil && !*autostart {
		dropStaleLauncher()
		fmt.Println("Orbyte is already in your app menu (installed by the package). Open it there, or run: orbyte app")
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	desktop := desktopEntry(exe)
	files := map[string][]byte{entry: []byte(desktop), icon: ui.Icon()}
	if _, err := os.Stat(systemLauncher); err == nil {
		files = nil // the package already put Orbyte in the menu; only autostart is added
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return err
		}
	}
	if *autostart {
		if err := os.MkdirAll(filepath.Dir(auto), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(auto, []byte(desktop), 0o644); err != nil {
			return err
		}
	}
	_ = exec.Command("update-desktop-database", filepath.Dir(entry)).Run()
	_ = exec.Command("gtk-update-icon-cache", "-q", "-t", filepath.Join(dataHome, "icons", "hicolor")).Run()
	fmt.Println("Orbyte is in your app menu. Open it there, or run: orbyte app")
	if *autostart {
		fmt.Println("It also opens when you log in.")
	}
	return nil
}

// desktopEntry is the freedesktop.org launcher for Orbyte.
func desktopEntry(exe string) string {
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Orbyte
GenericName=Agent orchestrator
Comment=A local crew of Claude Code agents, from Jira ticket to tested pull request
Exec=%s app
Icon=orbyte
Terminal=false
Categories=Development;
Keywords=claude;agents;jira;pull request;
StartupWMClass=Orbyte
`, desktopExecQuote(exe))
}

// desktopExecQuote quotes a path for a desktop entry's Exec key.
func desktopExecQuote(p string) string {
	if !strings.ContainsAny(p, " \t\"'\\$`") {
		return p
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$", `\$`)
	return `"` + r.Replace(p) + `"`
}

// systemLauncher is where the .deb package puts Orbyte's menu entry. Its name
// is the window's application id, which GNOME on Wayland uses to match the
// window to its icon. (0.3.1 used orbyte.desktop.)
const systemLauncher = "/usr/share/applications/dev.getorbyte.Orbyte.desktop"

// windowHelper finds Orbyte's GTK window program: installed by the .deb, or
// next to this binary in a source checkout (desktop/linux/orbyte-window).
func windowHelper() string {
	cands := []string{"/usr/lib/orbyte/orbyte-window"}
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		dir := filepath.Dir(exe)
		cands = append(cands, filepath.Join(dir, "orbyte-window"),
			filepath.Join(dir, "..", "lib", "orbyte", "orbyte-window"),
			filepath.Join(dir, "desktop", "linux", "orbyte-window"))
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return c
		}
	}
	return ""
}

// dropStaleLauncher removes a per-user menu entry (from an older
// `orbyte install-app`) once the package's entry exists. The per-user file has
// the same name, so the desktop shows it instead of the package's; when it
// points at a binary that has moved or was deleted, Orbyte vanishes from the
// app menu. Only a file Orbyte wrote is removed.
func dropStaleLauncher() {
	if runtime.GOOS != "linux" {
		return
	}
	if _, err := os.Stat(systemLauncher); err != nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(home, ".local", "share")
	}
	entry := filepath.Join(dataHome, "applications", "orbyte.desktop")
	raw, err := os.ReadFile(entry)
	if err != nil || !strings.Contains(string(raw), "StartupWMClass=Orbyte") {
		return
	}
	if os.Remove(entry) == nil {
		_ = exec.Command("update-desktop-database", filepath.Dir(entry)).Run()
	}
}
