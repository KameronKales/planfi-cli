//go:build !windows

package cli

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/planning/continuity"
)

func TestContinuityBundlePassphraseFileFIFORejectedWithoutBlocking(t *testing.T) {
	t.Setenv("PLANFI_DB", "")
	t.Setenv("PLANFI_BACKUP_PASSPHRASE", "")

	rootSchema, _, _ := loadInstalledBundleReceiptSchema(t)
	_, memTarget := newPacketTestHousehold(t)

	const pathSentinel = "FIFO_PATH_SENTINEL_4a5b6c"
	dir := filepath.Join(t.TempDir(), pathSentinel)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	fifoPath := filepath.Join(dir, "pass-"+pathSentinel+".fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("syscall.Mkfifo: %v", err)
	}
	fifoLink := filepath.Join(dir, "pass-link-"+pathSentinel+".fifo")
	if err := os.Symlink(fifoPath, fifoLink); err != nil {
		t.Fatalf("os.Symlink: %v", err)
	}

	// Create one valid bundle so verify-bundle exercises the passphrase-file path.
	bundlePath := filepath.Join(dir, "valid.bundle")
	if out, err := runCLIWithContext(context.Background(), "valid-fifo-test-pass\n",
		"--db", memTarget, "--json",
		"packet", "continuity", "--as-of", "2026-06-15", "--passphrase-stdin", "--bundle", bundlePath,
	); err != nil {
		t.Fatalf("setup bundle export failed: %v\nout=%s", err, out)
	}

	unblockFIFO := func() {
		go func() {
			if w, err := os.OpenFile(fifoPath, os.O_WRONLY, 0); err == nil {
				_ = w.Close()
			}
		}()
	}

	type cliResult struct {
		out string
		err error
	}

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "export_direct_fifo",
			args: []string{"--db", memTarget, "--json", "packet", "continuity", "--as-of", "2026-06-15", "--passphrase-file", fifoPath, "--bundle", filepath.Join(dir, "out1.bundle")},
		},
		{
			name: "export_symlink_fifo",
			args: []string{"--db", memTarget, "--json", "packet", "continuity", "--as-of", "2026-06-15", "--passphrase-file", fifoLink, "--bundle", filepath.Join(dir, "out2.bundle")},
		},
		{
			name: "verify_direct_fifo",
			args: []string{"--json", "packet", "verify-bundle", "--passphrase-file", fifoPath, bundlePath},
		},
		{
			name: "verify_symlink_fifo",
			args: []string{"--json", "packet", "verify-bundle", "--passphrase-file", fifoLink, bundlePath},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan cliResult, 1)
			go func() {
				out, err := runCLIWithContext(context.Background(), "", tc.args...)
				done <- cliResult{out: out, err: err}
			}()

			select {
			case res := <-done:
				if res.err == nil {
					t.Fatalf("%s: expected invalid_input error, got success: %s", tc.name, res.out)
				}
				assertNoSentinels(t, tc.name, []string{pathSentinel}, res.out, res.err)
				env := validateJSONAgainstSchema(t, tc.name, rootSchema, []byte(res.out))
				if env["ok"] != false {
					t.Fatalf("%s: ok = %v, want false", tc.name, env["ok"])
				}
				errObj := env["error"].(map[string]any)
				if got := errObj["code"].(string); got != string(continuity.ErrorCodeInvalidInput) {
					t.Fatalf("%s: error.code = %q, want %q", tc.name, got, continuity.ErrorCodeInvalidInput)
				}
			case <-time.After(500 * time.Millisecond):
				unblockFIFO()
				t.Fatalf("%s: blocked on FIFO passphrase file with no writer past 500ms", tc.name)
			}
		})
	}
}
