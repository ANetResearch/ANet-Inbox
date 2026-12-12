package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestInstallScript runs install.sh with /bin/sh, a temporary home and a
// release in a local directory (file://): nothing goes to the network, and
// systemctl is never called. (The test names keep the temporary paths free
// of characters a systemd unit would need quoted.)
func TestInstallScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the test covers the Linux installation")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	asset := "anet-inbox-linux-" + runtime.GOARCH
	binary := []byte("#!/bin/sh\necho fake anet-inbox\n")
	release := func(t *testing.T, sums string) string {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, asset), binary, 0o644)
		os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o644)
		return dir
	}
	sum := sha256.Sum256(binary)
	good := hex.EncodeToString(sum[:])
	sums := good + "  " + asset + "\n" + strings.Repeat("0", 64) + "  anet-inbox-darwin-arm64\n"
	type result struct {
		out  string
		ok   bool
		home string
		tmp  string
	}
	run := func(t *testing.T, args ...string) result {
		t.Helper()
		home, tmp := t.TempDir(), t.TempDir()
		cmd := exec.Command("/bin/sh", append([]string{script}, args...)...)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + tmp, "LANG=C", "USER=test"}
		cmd.Dir = home
		out, err := cmd.CombinedOutput()
		return result{string(out), err == nil, home, tmp}
	}
	files := func(t *testing.T, root string) []string {
		var out []string
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(root, p)
				out = append(out, rel)
			}
			return nil
		})
		slices.Sort(out)
		return out
	}
	rel := release(t, sums)

	t.Run("asks first", func(t *testing.T) {
		r := run(t)
		if r.ok || !strings.Contains(r.out, "no terminal to ask on") {
			t.Fatalf("%v %s", r.ok, r.out)
		}
		for _, want := range []string{
			"download https://github.com/ANetResearch/ANet-Inbox/releases/download/v0.3.1/SHA256SUMS",
			"download https://github.com/ANetResearch/ANet-Inbox/releases/download/v0.3.1/" + asset,
			"install " + filepath.Join(r.home, ".local/bin/anet-inbox") + " (mode 0755)",
			"write " + filepath.Join(r.home, ".config/systemd/user/anet-inbox.service") + " (mode 0644)",
			"does not use sudo",
		} {
			if !strings.Contains(r.out, want) {
				t.Errorf("the plan lacks %q:\n%s", want, r.out)
			}
		}
		if f := files(t, r.home); len(f) != 0 {
			t.Fatalf("wrote %v", f)
		}
	})

	t.Run("installs", func(t *testing.T) {
		r := run(t, "--yes", "--base-url", "file://"+rel)
		if !r.ok {
			t.Fatal(r.out)
		}
		if f := files(t, r.home); !slices.Equal(f, []string{".config/systemd/user/anet-inbox.service", ".local/bin/anet-inbox"}) {
			t.Fatalf("files %v", f)
		}
		bin := filepath.Join(r.home, ".local/bin/anet-inbox")
		got, _ := os.ReadFile(bin)
		st, _ := os.Stat(bin)
		if string(got) != string(binary) || st.Mode().Perm() != 0o755 {
			t.Fatalf("binary %q %v", got, st.Mode())
		}
		unit := filepath.Join(r.home, ".config/systemd/user/anet-inbox.service")
		u, _ := os.ReadFile(unit)
		ust, _ := os.Stat(unit)
		for _, want := range []string{"ExecStart=" + bin + " serve\n", "Environment=ANET_INBOX_DIR=" + filepath.Join(r.home, ".anet-inbox") + "\n", "WantedBy=default.target"} {
			if !strings.Contains(string(u), want) {
				t.Errorf("unit lacks %q:\n%s", want, u)
			}
		}
		if ust.Mode().Perm() != 0o644 {
			t.Errorf("unit mode %v", ust.Mode())
		}
		if !strings.Contains(r.out, "SHA-256 verified: "+good) || !strings.Contains(r.out, "systemctl --user daemon-reload") {
			t.Errorf("output:\n%s", r.out)
		}
		if f := files(t, r.tmp); len(f) != 0 {
			t.Fatalf("temporary files left: %v", f)
		}
	})

	t.Run("checksum differs", func(t *testing.T) {
		bad := release(t, strings.Repeat("ab", 32)+"  "+asset+"\n")
		r := run(t, "--yes", "--base-url", "file://"+bad)
		if r.ok || !strings.Contains(r.out, "nothing was installed") {
			t.Fatalf("%v %s", r.ok, r.out)
		}
		if f := files(t, r.home); len(f) != 0 {
			t.Fatalf("wrote %v", f)
		}
		if f := files(t, r.tmp); len(f) != 0 {
			t.Fatalf("temporary files left: %v", f)
		}
	})

	t.Run("checksum missing", func(t *testing.T) {
		r := run(t, "--yes", "--base-url", "file://"+release(t, good+"  anet-inbox-other\n"))
		if r.ok || !strings.Contains(r.out, "gives no SHA-256 for "+asset) {
			t.Fatalf("%v %s", r.ok, r.out)
		}
		r = run(t, "--yes", "--base-url", "file://"+release(t, good+"  "+asset+"\n"+good+"  "+asset+"\n"))
		if r.ok {
			t.Fatalf("two lines for the asset: %s", r.out)
		}
	})

	t.Run("unsafe options", func(t *testing.T) {
		for _, args := range [][]string{
			{"--yes", "--base-url", "http://example.invalid/release"},
			{"--yes", "--base-url", "ftp://example.invalid/release"},
			{"--yes", "--version", "../../evil"},
			{"--yes", "--version", "1.0;rm"},
			{"--yes", "--prefix", "relative/dir"},
			{"--yes", "--unknown"},
		} {
			if r := run(t, args...); r.ok || !strings.Contains(r.out, "install.sh: ") {
				t.Errorf("%v: %v %s", args, r.ok, r.out)
			}
		}
	})

	t.Run("unit kept or left out", func(t *testing.T) {
		r := run(t, "--yes", "--no-service", "--base-url", "file://"+rel)
		if !r.ok {
			t.Fatal(r.out)
		}
		if f := files(t, r.home); !slices.Equal(f, []string{".local/bin/anet-inbox"}) {
			t.Fatalf("files %v", f)
		}
		home, tmp := t.TempDir(), t.TempDir()
		unit := filepath.Join(home, ".config/systemd/user/anet-inbox.service")
		os.MkdirAll(filepath.Dir(unit), 0o755)
		os.WriteFile(unit, []byte("[Unit]\nDescription=mine\n"), 0o644)
		cmd := exec.Command("/bin/sh", script, "--yes", "--prefix", filepath.Join(home, "opt"), "--base-url", "file://"+rel)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + tmp, "LANG=C"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(string(out))
		}
		prev, _ := os.ReadFile(unit + ".prev")
		now, _ := os.ReadFile(unit)
		if string(prev) != "[Unit]\nDescription=mine\n" || !strings.Contains(string(now), "ExecStart="+filepath.Join(home, "opt/bin/anet-inbox")+" serve") {
			t.Fatalf("prev %q now %q", prev, now)
		}
		if !strings.Contains(string(out), "is not on PATH") {
			t.Errorf("no PATH note:\n%s", out)
		}
	})

	t.Run("npm package", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "npm", "package.json"))
		if err != nil {
			t.Fatal(err)
		}
		var pkg map[string]any
		if err := json.Unmarshal(raw, &pkg); err != nil {
			t.Fatal(err)
		}
		sh, _ := os.ReadFile(script)
		if !strings.Contains(string(sh), "\nVERSION="+fmt.Sprint(pkg["version"])+"\n") {
			t.Errorf("npm/package.json has version %v, install.sh another", pkg["version"])
		}
		for _, k := range []string{"scripts", "dependencies", "optionalDependencies", "peerDependencies", "bundleDependencies", "gypfile"} {
			if _, ok := pkg[k]; ok {
				t.Errorf("npm/package.json has %q: installing the package must run nothing", k)
			}
		}
		node, err := exec.LookPath("node")
		if err != nil {
			t.Skip("node is not installed")
		}
		pkgDir := t.TempDir()
		os.MkdirAll(filepath.Join(pkgDir, "bin"), 0o755)
		js, _ := os.ReadFile(filepath.Join("..", "..", "npm", "bin", "anet-inbox-install.js"))
		os.WriteFile(filepath.Join(pkgDir, "bin", "anet-inbox-install.js"), js, 0o755)
		os.WriteFile(filepath.Join(pkgDir, "install.sh"), sh, 0o644)
		home, tmp := t.TempDir(), t.TempDir()
		cmd := exec.Command(node, filepath.Join(pkgDir, "bin", "anet-inbox-install.js"), "--yes", "--base-url", "file://"+rel)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + tmp, "LANG=C"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(string(out))
		}
		if f := files(t, home); !slices.Equal(f, []string{".config/systemd/user/anet-inbox.service", ".local/bin/anet-inbox"}) {
			t.Fatalf("files %v", f)
		}
		// Its exit status is the script's.
		cmd = exec.Command(node, filepath.Join(pkgDir, "bin", "anet-inbox-install.js"), "--yes", "--base-url", "http://example.invalid")
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + tmp, "LANG=C"}
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("succeeded: %s", out)
		}
	})

	t.Run("no unit for a path that needs quoting", func(t *testing.T) {
		home, tmp := filepath.Join(t.TempDir(), "my home"), t.TempDir()
		os.MkdirAll(home, 0o755)
		cmd := exec.Command("/bin/sh", script, "--yes", "--base-url", "file://"+rel)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + tmp, "LANG=C"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(string(out))
		}
		if f := files(t, home); !slices.Equal(f, []string{".local/bin/anet-inbox"}) || !strings.Contains(string(out), "needs quoting in a systemd unit") {
			t.Fatalf("files %v:\n%s", f, out)
		}
	})
}
