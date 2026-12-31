package tzdb_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/internal/tzdb"
)

func TestLoadLocationPinnedIANA(t *testing.T) {
	for _, valid := range []string{
		"UTC",
		"Etc/UTC",
		"America/New_York",
		"America/Los_Angeles",
		"Europe/London",
		"Asia/Tokyo",
		"Pacific/Auckland",
		"America/Indiana/Indianapolis",
	} {
		loc, err := tzdb.LoadLocation(valid)
		if err != nil || loc == nil {
			t.Fatalf("LoadLocation(%q) = (%v, %v), want valid location", valid, loc, err)
		}
		if !tzdb.IsValid(valid) {
			t.Fatalf("IsValid(%q) = false, want true", valid)
		}
	}

	for _, invalid := range []string{
		"",
		"Local",
		"local",
		"localtime",
		"LOCALTIME",
		"../UTC",
		"/UTC",
		"UTC ",
		" UTC",
		"America\\New_York",
		"america/new_york",
		"Mars/Olympus",
		"UTC\n",
	} {
		if loc, err := tzdb.LoadLocation(invalid); err == nil {
			t.Fatalf("LoadLocation(%q) unexpectedly succeeded: %v", invalid, loc)
		}
		if tzdb.IsValid(invalid) {
			t.Fatalf("IsValid(%q) = true, want false", invalid)
		}
	}
}

func TestLoadLocationConcurrentRaceSafety(t *testing.T) {
	zones := []string{"UTC", "America/New_York", "Europe/London", "Asia/Tokyo", "Pacific/Auckland"}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				z := zones[(id+i)%len(zones)]
				loc, err := tzdb.LoadLocation(z)
				if err != nil || loc == nil {
					t.Errorf("concurrent LoadLocation(%q): %v", z, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestLoadLocationIgnoresConflictingHostZoneinfoInFreshProcess(t *testing.T) {
	const childEnv = "PLANFI_TZDB_HOST_ZONEINFO_CHILD"
	if os.Getenv(childEnv) == "1" {
		// 1. Confirm the conflicting ZONEINFO directory actually poisons stdlib time.LoadLocation.
		poisonedNY, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Fatalf("expected poisoned host time.LoadLocation(America/New_York) to succeed: %v", err)
		}
		instant := time.Date(2026, 6, 2, 1, 30, 0, 0, time.UTC)
		if got := instant.In(poisonedNY).Format(time.DateOnly); got != "2026-06-02" {
			t.Fatalf("host ZONEINFO poison did not take effect: got %s, want 2026-06-02", got)
		}
		if _, err := time.LoadLocation("localtime"); err != nil {
			t.Fatalf("expected poisoned host time.LoadLocation(localtime) to succeed: %v", err)
		}

		// 2. Confirm tzdb.LoadLocation ignores host ZONEINFO and stays pinned to embedded IANA data.
		pinnedNY, err := tzdb.LoadLocation("America/New_York")
		if err != nil {
			t.Fatalf("tzdb.LoadLocation(America/New_York): %v", err)
		}
		if got := instant.In(pinnedNY).Format(time.DateOnly); got != "2026-06-01" {
			t.Fatalf("tzdb pinned America/New_York resolved 2026-06-02T01:30:00Z to %s, want 2026-06-01", got)
		}
		if _, err := tzdb.LoadLocation("localtime"); err == nil {
			t.Fatal("tzdb.LoadLocation(localtime) unexpectedly succeeded under poisoned host ZONEINFO")
		}
		return
	}

	utcBytes, err := tzdb.ReadTZData("UTC")
	if err != nil {
		t.Fatalf("ReadTZData(UTC): %v", err)
	}
	poisonDir := t.TempDir()
	nyPath := filepath.Join(poisonDir, "America", "New_York")
	if err := os.MkdirAll(filepath.Dir(nyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nyPath, utcBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(poisonDir, "localtime"), utcBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestLoadLocationIgnoresConflictingHostZoneinfoInFreshProcess$")
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, "ZONEINFO") || key == childEnv {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, childEnv+"=1", "ZONEINFO="+poisonDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fresh-process ZONEINFO isolation test failed: %v\n%s", err, string(out))
	}
}
