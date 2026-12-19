package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestInstallScriptAliasGuard runs the real installer with a fake curl and a
// pre-existing regular file at the alias path. It must refuse to replace it.
func TestInstallScriptAliasGuard(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("install.sh supports Linux and macOS")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}

	root := t.TempDir()
	installDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	aliasPath := filepath.Join(installDir, "update-go-tools")
	if err := os.WriteFile(aliasPath, []byte("keep me"), 0o755); err != nil {
		t.Fatal(err)
	}

	archive := fmt.Sprintf("helm_v0.0.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(root, "stage")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	helmBin := filepath.Join(stage, "helm")
	if err := os.WriteFile(helmBin, []byte("#!/bin/sh\necho Helm v0.0.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(src, archive)
	if out, err := exec.Command("tar", "-czf", archivePath, "-C", stage, "helm").CombinedOutput(); err != nil {
		t.Fatalf("tar: %v\n%s", err, out)
	}
	data, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	checksums := fmt.Sprintf("%x  %s\n", sha256.Sum256(data), archive)
	if err := os.WriteFile(filepath.Join(src, "checksums.txt"), []byte(checksums), 0o644); err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(root, "fakebin")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	curl := `#!/bin/sh
url=""; dest=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) dest="$2"; shift 2 ;;
    http*) url="$1"; shift ;;
    *) shift ;;
  esac
done
case "$url" in
  */checksums.txt) cp "$SRC/checksums.txt" "$dest" ;;
  */"$ARCHIVE") cp "$SRC/$ARCHIVE" "$dest" ;;
  *) exit 22 ;;
esac
`
	if err := os.WriteFile(filepath.Join(fakeBin, "curl"), []byte(curl), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("sh", filepath.Join("..", "..", "install.sh"))
	cmd.Env = append(os.Environ(),
		"VERSION=v0.0.0",
		"INSTALL_DIR="+installDir,
		"SRC="+src,
		"ARCHIVE="+archive,
		"PATH="+fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("installer replaced an existing regular file; output:\n%s", out)
	}
	if !strings.Contains(string(out), "refusing to replace") {
		t.Errorf("expected a guard diagnostic, got:\n%s", out)
	}
	kept, err := os.ReadFile(aliasPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(kept) != "keep me" {
		t.Errorf("alias file was modified: %q", kept)
	}
}
