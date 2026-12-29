package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadBackupPassphraseChannelsAndBounds(t *testing.T) {
	t.Setenv(BackupPassphraseEnvVar, "")

	exactMax := strings.Repeat("p", MaxBackupPassphraseBytes)
	tooLong := exactMax + "x"

	t.Run("stdin_channels_and_bounds", func(t *testing.T) {
		if _, err := ReadBackupPassphrase(PassphraseOptions{UseStdin: true}, nil); !errors.Is(err, ErrInput) {
			t.Fatalf("nil stdin err = %v, want ErrInput", err)
		}
		if _, err := ReadBackupPassphrase(PassphraseOptions{UseStdin: true}, strings.NewReader("")); !errors.Is(err, ErrPassphraseEmpty) {
			t.Fatalf("empty stdin err = %v, want ErrPassphraseEmpty", err)
		}
		if _, err := ReadBackupPassphrase(PassphraseOptions{UseStdin: true}, strings.NewReader("\r\n")); !errors.Is(err, ErrPassphraseEmpty) {
			t.Fatalf("newline-only stdin err = %v, want ErrPassphraseEmpty", err)
		}

		pass, err := ReadBackupPassphrase(PassphraseOptions{UseStdin: true}, strings.NewReader(exactMax+"\r\nsecond-line\n"))
		if err != nil {
			t.Fatalf("4096-byte stdin failed: %v", err)
		}
		if string(pass) != exactMax {
			t.Fatalf("4096-byte stdin len = %d, want %d", len(pass), MaxBackupPassphraseBytes)
		}
		clear(pass)

		if _, err := ReadBackupPassphrase(PassphraseOptions{UseStdin: true}, strings.NewReader(tooLong+"\n")); !errors.Is(err, ErrPassphraseTooLong) {
			t.Fatalf("4097-byte stdin err = %v, want ErrPassphraseTooLong", err)
		}
	})

	t.Run("file_channel_and_bounds", func(t *testing.T) {
		dir := t.TempDir()

		if _, err := ReadBackupPassphrase(PassphraseOptions{HasFile: true, File: "   "}, nil); !errors.Is(err, ErrPassphraseChannel) {
			t.Fatalf("empty file path err = %v, want ErrPassphraseChannel", err)
		}
		if _, err := ReadBackupPassphrase(PassphraseOptions{HasFile: true, File: dir}, nil); !errors.Is(err, ErrPassphraseChannel) {
			t.Fatalf("directory as file err = %v, want ErrPassphraseChannel", err)
		}
		if _, err := ReadBackupPassphrase(PassphraseOptions{HasFile: true, File: filepath.Join(dir, "missing.txt")}, nil); !errors.Is(err, ErrPassphraseChannel) {
			t.Fatalf("missing file err = %v, want ErrPassphraseChannel", err)
		}

		emptyFile := filepath.Join(dir, "empty.txt")
		if err := os.WriteFile(emptyFile, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadBackupPassphrase(PassphraseOptions{HasFile: true, File: emptyFile}, nil); !errors.Is(err, ErrPassphraseEmpty) {
			t.Fatalf("empty file err = %v, want ErrPassphraseEmpty", err)
		}

		maxFile := filepath.Join(dir, "max.txt")
		if err := os.WriteFile(maxFile, []byte(exactMax+"\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		pass, err := ReadBackupPassphrase(PassphraseOptions{HasFile: true, File: maxFile}, nil)
		if err != nil {
			t.Fatalf("4096-byte file failed: %v", err)
		}
		if string(pass) != exactMax {
			t.Fatalf("4096-byte file len = %d, want %d", len(pass), MaxBackupPassphraseBytes)
		}
		clear(pass)

		overFile := filepath.Join(dir, "over.txt")
		if err := os.WriteFile(overFile, []byte(tooLong+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadBackupPassphrase(PassphraseOptions{HasFile: true, File: overFile}, nil); !errors.Is(err, ErrPassphraseTooLong) {
			t.Fatalf("4097-byte file err = %v, want ErrPassphraseTooLong", err)
		}
	})

	t.Run("env_and_fallback_channels", func(t *testing.T) {
		if _, err := ReadBackupPassphrase(PassphraseOptions{}, nil); !errors.Is(err, ErrPassphraseRequired) {
			t.Fatalf("no channel err = %v, want ErrPassphraseRequired", err)
		}
		if _, err := ReadBackupPassphrase(PassphraseOptions{HasEnv: true, Env: ""}, nil); !errors.Is(err, ErrPassphraseChannel) {
			t.Fatalf("empty env name err = %v, want ErrPassphraseChannel", err)
		}
		if _, err := ReadBackupPassphrase(PassphraseOptions{HasEnv: true, Env: "PLANFI_TEST_UNSET_PASS_VAR"}, nil); !errors.Is(err, ErrPassphraseChannel) {
			t.Fatalf("unset env var err = %v, want ErrPassphraseChannel", err)
		}

		t.Setenv("PLANFI_TEST_CUSTOM_PASS", exactMax)
		pass, err := ReadBackupPassphrase(PassphraseOptions{HasEnv: true, Env: "PLANFI_TEST_CUSTOM_PASS"}, nil)
		if err != nil {
			t.Fatalf("4096-byte env failed: %v", err)
		}
		if string(pass) != exactMax {
			t.Fatalf("env len = %d, want %d", len(pass), MaxBackupPassphraseBytes)
		}
		clear(pass)

		t.Setenv("PLANFI_TEST_CUSTOM_PASS", tooLong)
		if _, err := ReadBackupPassphrase(PassphraseOptions{HasEnv: true, Env: "PLANFI_TEST_CUSTOM_PASS"}, nil); !errors.Is(err, ErrPassphraseTooLong) {
			t.Fatalf("4097-byte env err = %v, want ErrPassphraseTooLong", err)
		}

		t.Setenv(BackupPassphraseEnvVar, exactMax)
		pass, err = ReadBackupPassphrase(PassphraseOptions{}, nil)
		if err != nil {
			t.Fatalf("fallback env failed: %v", err)
		}
		if string(pass) != exactMax {
			t.Fatalf("fallback len = %d, want %d", len(pass), MaxBackupPassphraseBytes)
		}
		clear(pass)

		t.Setenv(BackupPassphraseEnvVar, tooLong)
		if _, err := ReadBackupPassphrase(PassphraseOptions{}, nil); !errors.Is(err, ErrPassphraseTooLong) {
			t.Fatalf("4097-byte fallback err = %v, want ErrPassphraseTooLong", err)
		}
	})

	t.Run("conflicting_channels", func(t *testing.T) {
		conflicts := []PassphraseOptions{
			{HasFile: true, File: "a", HasEnv: true, Env: "B"},
			{HasFile: true, File: "a", UseStdin: true},
			{HasEnv: true, Env: "B", UseStdin: true},
			{HasFile: true, File: "a", HasEnv: true, Env: "B", UseStdin: true},
		}
		for _, opts := range conflicts {
			if _, err := ReadBackupPassphrase(opts, strings.NewReader("secret\n")); !errors.Is(err, ErrPassphraseConflict) {
				t.Fatalf("conflict %+v err = %v, want ErrPassphraseConflict", opts, err)
			}
		}
	})
}
