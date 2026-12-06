package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadsDirReadsXDGAndNeverWatchesHome(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "cfg")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HESPERA_DOWNLOADS_DIR", "")
	dirs := filepath.Join(cfg, "user-dirs.dirs")
	if got := downloadsDir(); got != filepath.Join(home, "Downloads") {
		t.Fatalf("no user-dirs: %q", got)
	}
	os.WriteFile(dirs, []byte("# comment\nXDG_DOWNLOAD_DIR=\"$HOME/Téléchargements\"\n"), 0o644)
	if got := downloadsDir(); got != filepath.Join(home, "Téléchargements") {
		t.Fatalf("localized: %q", got)
	}
	os.WriteFile(dirs, []byte("XDG_DOWNLOAD_DIR=\"$HOME/\"\n"), 0o644)
	if got := downloadsDir(); got != filepath.Join(home, "Downloads") {
		t.Fatalf("a disabled XDG folder ($HOME) must not be watched: %q", got)
	}
	t.Setenv("HESPERA_DOWNLOADS_DIR", "off")
	if got := downloadsDir(); got != "" {
		t.Fatalf("off: %q", got)
	}
	t.Setenv("HESPERA_DOWNLOADS_DIR", "/srv/dl")
	if got := downloadsDir(); got != "/srv/dl" {
		t.Fatalf("explicit: %q", got)
	}
}

func TestFromEnvDefaults(t *testing.T) {
	// Clear any env vars that might interfere.
	for _, k := range []string{
		"HESPERA_LISTEN", "HESPERA_DATA_DIR", "HESPERA_DB_PATH",
		"HESPERA_MEDIA_ROOT",
	} {
		os.Unsetenv(k)
	}

	cfg := FromEnv()
	if cfg.Listen != "127.0.0.1:8080" {
		t.Fatalf("expected loopback default Listen=127.0.0.1:8080, got %q", cfg.Listen)
	}
	// The defaults are now per-user and OS-appropriate (no container, runs as the
	// invoking user). Assert they match the resolvers and are absolute, rather
	// than a hard-coded Unix path.
	if want := defaultDataDir(); cfg.DataDir != want {
		t.Fatalf("expected DataDir=%q, got %q", want, cfg.DataDir)
	}
	if want := filepath.Join(defaultDataDir(), "hespera.sqlite"); cfg.DBPath != want {
		t.Fatalf("expected DBPath=%q, got %q", want, cfg.DBPath)
	}
	if want := defaultMediaRoot(); cfg.MediaRoot != want {
		t.Fatalf("expected MediaRoot=%q, got %q", want, cfg.MediaRoot)
	}
	for _, p := range []string{cfg.DataDir, cfg.DBPath, cfg.MediaRoot} {
		if !filepath.IsAbs(p) {
			t.Fatalf("default path must be absolute, got %q", p)
		}
	}
	if cfg.FFmpegConcurrentLimit != 4 {
		t.Fatalf("expected FFmpegConcurrentLimit=4, got %d", cfg.FFmpegConcurrentLimit)
	}
	if cfg.TrickplayCacheMaxBytes != 10<<30 {
		t.Fatalf("expected TrickplayCacheMaxBytes=10GiB, got %d", cfg.TrickplayCacheMaxBytes)
	}
}

func TestFromEnvCustom(t *testing.T) {
	os.Setenv("HESPERA_LISTEN", ":9090")
	os.Setenv("HESPERA_DATA_DIR", "/tmp/iso")
	defer func() {
		os.Unsetenv("HESPERA_LISTEN")
		os.Unsetenv("HESPERA_DATA_DIR")
	}()

	cfg := FromEnv()
	if cfg.Listen != ":9090" {
		t.Fatalf("expected Listen=:9090, got %q", cfg.Listen)
	}
	if cfg.DataDir != "/tmp/iso" {
		t.Fatalf("expected DataDir=/tmp/iso, got %q", cfg.DataDir)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{
			name: "valid_no_auth",
			cfg: Config{
				Listen:    ":8080",
				DataDir:   "/tmp/data",
				DBPath:    "/tmp/data/db.sqlite",
				MediaRoot: "/media",
			},
			wantErr: false,
		},
		{
			name: "relative_data_dir",
			cfg: Config{
				Listen:    ":8080",
				DataDir:   "relative/path",
				DBPath:    "/tmp/db.sqlite",
				MediaRoot: "/media",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error=%v, wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

func TestAllowedHostsFromEnv(t *testing.T) {
	t.Setenv("HESPERA_ALLOWED_HOSTS", " Media.Example.COM:443 , ,box.example.net., [::1]:8080")
	got := FromEnv().AllowedHosts
	want := []string{"media.example.com", "box.example.net", "::1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("AllowedHosts = %q, want %q", got, want)
	}
}
