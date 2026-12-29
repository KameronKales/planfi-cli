package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

var (
	packetTestMemOnce   sync.Once
	packetTestMemMu     sync.Mutex
	packetTestMemStores = map[string]household.Store{}
	packetTestMemSeq    int
)

type nonClosingMemStore struct {
	inner household.Store
}

func (s *nonClosingMemStore) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, fn)
}

func (s *nonClosingMemStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	return s.inner.Update(ctx, fn)
}

func (s *nonClosingMemStore) Close() error { return nil }

func registerPacketTestMemStore(t *testing.T, st household.Store) string {
	t.Helper()
	packetTestMemOnce.Do(func() {
		if err := planning.RegisterStore("packettestmem", func(_ context.Context, target string) (household.Store, error) {
			packetTestMemMu.Lock()
			s, ok := packetTestMemStores[target]
			packetTestMemMu.Unlock()
			if !ok {
				return nil, fmt.Errorf("unknown test store %q", target)
			}
			return &nonClosingMemStore{inner: s}, nil
		}); err != nil {
			panic(err)
		}
	})
	packetTestMemMu.Lock()
	packetTestMemSeq++
	target := fmt.Sprintf("packettestmem://case-%d", packetTestMemSeq)
	packetTestMemStores[target] = st
	packetTestMemMu.Unlock()
	t.Cleanup(func() {
		packetTestMemMu.Lock()
		delete(packetTestMemStores, target)
		packetTestMemMu.Unlock()
	})
	return target
}

func newPacketTestHousehold(t *testing.T) (*planning.Household, string) {
	t.Helper()
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	return h, registerPacketTestMemStore(t, st)
}

type packetJSONEnvelope struct {
	APIVersion int                         `json:"apiVersion"`
	OK         bool                        `json:"ok"`
	Result     planning.ExportPacketResult `json:"result"`
	Error      *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Pointer string `json:"pointer"`
	} `json:"error"`
}

func runPacketArgs(args ...string) (string, error) {
	var out bytes.Buffer
	err := Run(context.Background(), args, nil, &out)
	return out.String(), err
}

func assertStrictPacketHTML(t *testing.T, label, htmlStr string) {
	t.Helper()
	if !strings.HasPrefix(strings.TrimSpace(htmlStr), "<!doctype html>") {
		t.Errorf("%s: expected <!doctype html> prefix", label)
	}
	// Strip the standard XML SVG namespace URI before checking for external http:// URLs.
	sanitized := strings.ReplaceAll(htmlStr, `xmlns="http://www.w3.org/2000/svg"`, "")
	assertSpouseHTMLSecurityInvariants(t, sanitized)
}

func assertValidStandaloneSVG(t *testing.T, label, svgStr string) {
	t.Helper()
	trimmed := strings.TrimSpace(svgStr)
	if !strings.HasPrefix(trimmed, "<svg ") || !strings.HasSuffix(trimmed, "</svg>") {
		t.Fatalf("%s: expected standalone <svg>...</svg>, got prefix=%q", label, trimmed[:min(40, len(trimmed))])
	}
	lower := strings.ToLower(trimmed)
	for _, bad := range []string{"<script", "<foreignobject", "@import", "url(http"} {
		if strings.Contains(lower, bad) {
			t.Errorf("%s: SVG contains forbidden substring %q", label, bad)
		}
	}
	for _, tag := range htmlTagRe.FindAllString(trimmed, -1) {
		if htmlEventAttrRe.MatchString(tag) {
			t.Errorf("%s: SVG tag contains inline event handler: %s", label, tag)
		}
		lowerTag := strings.ToLower(tag)
		if strings.Contains(lowerTag, "href=") || strings.Contains(lowerTag, "src=") {
			t.Errorf("%s: SVG tag contains forbidden href/src attribute: %s", label, tag)
		}
	}
	dec := xml.NewDecoder(strings.NewReader(trimmed))
	for {
		_, err := dec.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			t.Fatalf("%s: invalid XML in SVG: %v", label, err)
		}
	}
}

func TestRunPacketHelpAndUsage(t *testing.T) {
	if !slices.Contains(commandNames, "packet") {
		t.Fatalf("commandNames missing \"packet\": %v", commandNames)
	}

	out, err := runPacketArgs("help")
	if err != nil {
		t.Fatalf("planfi help: %v", err)
	}
	if !strings.Contains(out, "packet") {
		t.Fatalf("planfi help missing packet entry:\n%s", out)
	}

	for _, args := range [][]string{
		{"help", "packet"},
		{"packet", "help"},
		{"packet", "--help"},
		{"packet", "-h"},
		{"packet", "spouse", "--help"},
	} {
		out, err := runPacketArgs(args...)
		if args[0] == "packet" {
			if !errors.Is(err, os.ErrInvalid) && err != nil && err.Error() != "flag: help requested" {
				t.Fatalf("args %v unexpected err: %v", args, err)
			}
		} else if err != nil {
			t.Fatalf("args %v err: %v", args, err)
		}
		for _, want := range []string{
			"spouse",
			"continuity",
			"ownership",
			"cpa",
			"estate",
			"--format",
			"--scope",
			"--out",
			"--force",
			"OpenReadOnly",
			"anyone with the bundle and passphrase can recover the entire household",
			"ViewScope applies only to the rendered packets",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("args %v help output missing %q:\n%s", args, want, out)
			}
		}
		if strings.Contains(out, "always opened read-only (OpenReadOnly) and projected") {
			t.Fatalf("args %v help output still misstates ViewScope as protecting the full bundle:\n%s", args, out)
		}
	}

	jsonHelpOut, err := runPacketArgs("--json", "help", "packet")
	if err != nil {
		t.Fatalf("planfi --json help packet: %v", err)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(jsonHelpOut), &env); err != nil {
		t.Fatalf("decode --json help packet: %v", err)
	}
	if env["ok"] != true {
		t.Fatalf("--json help packet ok=%v, want true", env["ok"])
	}
}

func TestPacketCLIFlagAndContractValidation(t *testing.T) {
	_, dbTarget := newPacketTestHousehold(t)

	invalidCases := []struct {
		name    string
		args    []string
		wantPtr string
	}{
		{name: "missing kind", args: []string{"--json", "--db", dbTarget, "packet"}, wantPtr: "/kind"},
		{name: "unknown kind", args: []string{"--json", "--db", dbTarget, "packet", "tax", "--as-of", "2026-06-15"}, wantPtr: "/kind"},
		{name: "svg on spouse", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--format", "svg"}, wantPtr: "/format"},
		{name: "svg on continuity", args: []string{"--json", "--db", dbTarget, "packet", "continuity", "--as-of", "2026-06-15", "--format", "svg"}, wantPtr: "/format"},
		{name: "svg on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--format", "svg"}, wantPtr: "/format"},
		{name: "blank format", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--format="}, wantPtr: "/format"},
		{name: "unknown format", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--format", "pdf"}, wantPtr: "/format"},
		{name: "tax-year on spouse", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--tax-year", "2026"}, wantPtr: "/taxYear"},
		{name: "tax-year zero on spouse", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--tax-year", "0"}, wantPtr: "/taxYear"},
		{name: "tax-year on continuity", args: []string{"--json", "--db", dbTarget, "packet", "continuity", "--as-of", "2026-06-15", "--tax-year", "2026"}, wantPtr: "/taxYear"},
		{name: "tax-year on ownership", args: []string{"--json", "--db", dbTarget, "packet", "ownership", "--as-of", "2026-06-15", "--tax-year", "2026"}, wantPtr: "/taxYear"},
		{name: "tax-year on estate", args: []string{"--json", "--db", dbTarget, "packet", "estate", "--as-of", "2026-06-15", "--tax-year", "2026"}, wantPtr: "/taxYear"},
		{name: "tax-year zero on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "0"}, wantPtr: "/taxYear"},
		{name: "tax-year blank on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year="}, wantPtr: "/taxYear"},
		{name: "tax-year octal 03751 on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "03751"}, wantPtr: "/taxYear"},
		{name: "tax-year octal 0o3751 on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "0o3751"}, wantPtr: "/taxYear"},
		{name: "tax-year hex 0x7e9 on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "0x7e9"}, wantPtr: "/taxYear"},
		{name: "tax-year 4-char hex 0x7e on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "0x7e"}, wantPtr: "/taxYear"},
		{name: "tax-year underscore 2_025 on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "2_025"}, wantPtr: "/taxYear"},
		{name: "tax-year plus +2025 on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "+2025"}, wantPtr: "/taxYear"},
		{name: "tax-year 5-digit 02025 on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "02025"}, wantPtr: "/taxYear"},
		{name: "tax-year four zeros on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "0000"}, wantPtr: "/taxYear"},
		{name: "tax-year below range 1899 on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "1899"}, wantPtr: "/taxYear"},
		{name: "tax-year above range 2200 on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "2200"}, wantPtr: "/taxYear"},
		{name: "tax-year after as-of on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "2027"}, wantPtr: "/taxYear"},
		{name: "scenario on cpa", args: []string{"--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--scenario", "default"}, wantPtr: "/scenario"},
		{name: "from-date on estate", args: []string{"--json", "--db", dbTarget, "packet", "estate", "--as-of", "2026-06-15", "--from-date", "2026-01-01"}, wantPtr: "/fromDate"},
		{name: "from-date equal as-of on spouse", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--from-date", "2026-06-15"}, wantPtr: "/fromDate"},
		{name: "unknown scope", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--scope", "admin"}, wantPtr: "/viewScope"},
		{name: "blank scope", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--scope="}, wantPtr: "/viewScope"},
		{name: "invalid as-of", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-02-30"}, wantPtr: "/asOf"},
		{name: "blank as-of", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of="}, wantPtr: "/asOf"},
		{name: "blank out", args: []string{"--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--out="}, wantPtr: "/out"},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := runPacketArgs(tc.args...)
			if err == nil {
				t.Fatalf("expected error for %v, got output:\n%s", tc.args, raw)
			}
			var env packetJSONEnvelope
			if uerr := json.Unmarshal([]byte(raw), &env); uerr != nil {
				t.Fatalf("decode error envelope: %v\nraw=%s", uerr, raw)
			}
			if env.APIVersion != 1 || env.OK || env.Error == nil {
				t.Fatalf("unexpected envelope: %+v", env)
			}
			if env.Error.Code != "invalid_input" {
				t.Fatalf("error.code = %q, want invalid_input (msg=%s)", env.Error.Code, env.Error.Message)
			}
			if env.Error.Pointer != tc.wantPtr {
				t.Fatalf("error.pointer = %q, want %q (msg=%s)", env.Error.Pointer, tc.wantPtr, env.Error.Message)
			}
		})
	}

	t.Run("conflicting db and missing db", func(t *testing.T) {
		t.Setenv("PLANFI_DB", "")
		if _, err := runPacketArgs("packet", "spouse", "--as-of", "2026-06-15"); err == nil {
			t.Fatal("expected error when neither --db nor PLANFI_DB is provided")
		}
		if _, err := runPacketArgs("--db", dbTarget, "packet", "--db", "other.sqlite", "spouse", "--as-of", "2026-06-15"); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput on conflicting --db, got %v", err)
		}
		if _, err := runPacketArgs("--db", dbTarget, "packet", "spouse", "unexpected-arg"); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput on extra positional arg, got %v", err)
		}
	})
}

func TestPacketCLIAllFiveKindsFormatsScopesAndJSONEnvelope(t *testing.T) {
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	seedCLICPAWorkedCase1(t, h)
	ctx := context.Background()
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alice): %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "family-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Example Family Revocable Trust"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(family-trust): %v", err)
	}
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		Payload: planning.EstateInstrument{
			ID:          "rev-trust",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:family-trust"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:alice", Priority: 1},
			},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveEstateInstrument: %v", err)
	}
	dbTarget := registerPacketTestMemStore(t, st)

	// Override packetNow to verify default --as-of behavior.
	origNow := packetNow
	packetNow = func() time.Time { return time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { packetNow = origNow })

	for _, kind := range planning.AllPacketKinds() {
		t.Run("html_default_and_json_envelope/"+string(kind), func(t *testing.T) {
			// Default CLI format is html, default as-of is packetNow() -> 2026-06-15.
			htmlOut, err := runPacketArgs("--db", dbTarget, "packet", string(kind))
			if err != nil {
				t.Fatalf("planfi packet %s: %v", kind, err)
			}
			assertStrictPacketHTML(t, string(kind), htmlOut)

			// --json envelope emits ExportPacketResult with HTML and SHA-256 PacketDigest matching rendered HTML.
			jsonEnvOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", string(kind))
			if err != nil {
				t.Fatalf("planfi --json packet %s: %v", kind, err)
			}
			var env packetJSONEnvelope
			if err := json.Unmarshal([]byte(jsonEnvOut), &env); err != nil {
				t.Fatalf("unmarshal envelope: %v", err)
			}
			if env.APIVersion != 1 || !env.OK {
				t.Fatalf("unexpected envelope status: apiVersion=%d ok=%v", env.APIVersion, env.OK)
			}
			res := env.Result
			if res.SchemaVersion != 1 || res.Kind != kind || res.Format != planning.PacketFormatHTML {
				t.Fatalf("unexpected result header: %+v", res)
			}
			if res.AsOf != "2026-06-15" {
				t.Fatalf("AsOf = %q, want 2026-06-15", res.AsOf)
			}
			if res.ScopeMeta.ViewScope != kind.DefaultViewScope() {
				t.Fatalf("ScopeMeta.ViewScope = %q, want %q", res.ScopeMeta.ViewScope, kind.DefaultViewScope())
			}
			if res.HTML != htmlOut {
				t.Fatalf("envelope HTML differs from stdout HTML for %s", kind)
			}
			wantHash := sha256.Sum256([]byte(htmlOut))
			if res.PacketDigest != hex.EncodeToString(wantHash[:]) {
				t.Fatalf("PacketDigest = %q, want sha256(HTML)=%q", res.PacketDigest, hex.EncodeToString(wantHash[:]))
			}
		})

		t.Run("format_json/"+string(kind), func(t *testing.T) {
			rawJSON, err := runPacketArgs("--db", dbTarget, "packet", string(kind), "--as-of", "2026-06-15", "--format", "json")
			if err != nil {
				t.Fatalf("planfi packet %s --format json: %v", kind, err)
			}
			var res planning.ExportPacketResult
			if err := json.Unmarshal([]byte(rawJSON), &res); err != nil {
				t.Fatalf("decode ExportPacketResult: %v", err)
			}
			if res.Format != planning.PacketFormatJSON || res.HTML != "" || res.SVG != "" {
				t.Fatalf("unexpected json format result: format=%s html=%d svg=%d", res.Format, len(res.HTML), len(res.SVG))
			}
			wantDigest, err := planning.ComputeExportPacketDigest(res)
			if err != nil {
				t.Fatalf("ComputeExportPacketDigest: %v", err)
			}
			if res.PacketDigest != wantDigest {
				t.Fatalf("JSON PacketDigest = %q, want %q", res.PacketDigest, wantDigest)
			}
		})
	}

	for _, kind := range []planning.PacketKind{planning.PacketKindOwnership, planning.PacketKindEstate} {
		t.Run("format_svg/"+string(kind), func(t *testing.T) {
			svgOut, err := runPacketArgs("--db", dbTarget, "packet", string(kind), "--as-of", "2026-06-15", "--format", "svg")
			if err != nil {
				t.Fatalf("planfi packet %s --format svg: %v", kind, err)
			}
			assertValidStandaloneSVG(t, string(kind), svgOut)

			envOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", string(kind), "--as-of", "2026-06-15", "--format", "svg")
			if err != nil {
				t.Fatalf("planfi --json packet %s --format svg: %v", kind, err)
			}
			var env packetJSONEnvelope
			if err := json.Unmarshal([]byte(envOut), &env); err != nil {
				t.Fatalf("decode svg envelope: %v", err)
			}
			if env.Result.Format != planning.PacketFormatSVG || env.Result.SVG != svgOut {
				t.Fatalf("SVG envelope mismatch for %s", kind)
			}
			wantHash := sha256.Sum256([]byte(svgOut))
			if env.Result.PacketDigest != hex.EncodeToString(wantHash[:]) {
				t.Fatalf("SVG PacketDigest = %q, want sha256(SVG)=%q", env.Result.PacketDigest, hex.EncodeToString(wantHash[:]))
			}
		})
	}

	t.Run("scope override and db placement", func(t *testing.T) {
		// --db passed after packet and --scope full override.
		envOut, err := runPacketArgs("--json", "packet", "--db", dbTarget, "cpa", "--as-of", "2026-06-15", "--scope", "full")
		if err != nil {
			t.Fatalf("packet with subcommand --db and --scope full: %v", err)
		}
		var env packetJSONEnvelope
		if err := json.Unmarshal([]byte(envOut), &env); err != nil {
			t.Fatalf("decode envelope: %v", err)
		}
		if env.Result.ScopeMeta.ViewScope != planning.ViewScopeFull {
			t.Fatalf("ScopeMeta.ViewScope = %q, want full", env.Result.ScopeMeta.ViewScope)
		}
	})
}

func TestPacketCLIOutAtomicPermissionsAndOverwriteRefusal(t *testing.T) {
	_, dbTarget := newPacketTestHousehold(t)
	outDir := t.TempDir()
	outFile := filepath.Join(outDir, "spouse-briefing.html")

	stdout, err := runPacketArgs("--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--out", outFile)
	if err != nil {
		t.Fatalf("first --out write failed: %v", err)
	}
	if strings.Contains(stdout, "<!doctype html>") {
		t.Fatalf("expected --out stdout to be summary only, not HTML body")
	}

	firstBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", outFile, err)
	}
	assertStrictPacketHTML(t, "outFile", string(firstBytes))

	if runtime.GOOS != "windows" {
		info, err := os.Stat(outFile)
		if err != nil {
			t.Fatalf("Stat(%s): %v", outFile, err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("file permissions = %04o, want 0600", perm)
		}
	}

	// Verify no leftover temp files remain in outDir.
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "spouse-briefing.html" {
		t.Fatalf("unexpected directory entries after atomic write: %v", entries)
	}

	// Re-running without --force must refuse overwrite and keep file bytes untouched.
	errJSON, err := runPacketArgs("--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--out", outFile)
	if err == nil {
		t.Fatal("expected overwrite refusal without --force")
	}
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist on overwrite refusal, got %v", err)
	}
	var errEnv packetJSONEnvelope
	if uerr := json.Unmarshal([]byte(errJSON), &errEnv); uerr != nil {
		t.Fatalf("decode overwrite error envelope: %v", uerr)
	}
	if errEnv.OK || errEnv.Error == nil || errEnv.Error.Code != "already_exists" {
		t.Fatalf("unexpected overwrite error envelope: %+v", errEnv)
	}
	afterRefusal, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("ReadFile after refusal: %v", err)
	}
	if !bytes.Equal(firstBytes, afterRefusal) {
		t.Fatal("overwrite refusal modified existing file")
	}

	// Make existing file permissive (0644) and verify --force atomically replaces it with 0600 and new content.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(outFile, 0o644); err != nil {
			t.Fatalf("Chmod 0644: %v", err)
		}
	}
	forceEnvOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", "ownership", "--as-of", "2026-06-15", "--format", "svg", "--out", outFile, "--force")
	if err != nil {
		t.Fatalf("--force overwrite failed: %v", err)
	}
	var forceEnv packetJSONEnvelope
	if err := json.Unmarshal([]byte(forceEnvOut), &forceEnv); err != nil {
		t.Fatalf("decode --force envelope: %v", err)
	}
	if !forceEnv.OK || forceEnv.Result.Format != planning.PacketFormatSVG {
		t.Fatalf("unexpected --force envelope: %+v", forceEnv)
	}
	overwrittenBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("ReadFile after --force: %v", err)
	}
	if string(overwrittenBytes) != forceEnv.Result.SVG {
		t.Fatal("overwritten file content does not match SVG in JSON envelope")
	}
	wantDigest := sha256.Sum256(overwrittenBytes)
	if forceEnv.Result.PacketDigest != hex.EncodeToString(wantDigest[:]) {
		t.Fatalf("PacketDigest = %q, want sha256(file)=%q", forceEnv.Result.PacketDigest, hex.EncodeToString(wantDigest[:]))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(outFile)
		if err != nil {
			t.Fatalf("Stat after --force: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("permissions after --force = %04o, want 0600", perm)
		}
	}

	// Directory as --out must fail cleanly.
	if _, err := runPacketArgs("--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--out", outDir, "--force"); err == nil {
		t.Fatal("expected error when --out is a directory")
	}
}

func TestPacketCLIWorkedCase1CPAParity(t *testing.T) {
	h, dbTarget := newPacketTestHousehold(t)
	seedCLICPAWorkedCase1(t, h)

	envOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "2026")
	if err != nil {
		t.Fatalf("planfi --json packet cpa: %v", err)
	}
	var env packetJSONEnvelope
	if err := json.Unmarshal([]byte(envOut), &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if !env.OK || env.Result.CPA == nil {
		t.Fatalf("expected ok CPA result: %+v", env)
	}
	cpa := env.Result.CPA
	if cpa.RealizedLots.TotalNetRealizedGain.String() != "3290.00" {
		t.Fatalf("TotalNetRealizedGain = %s, want 3290.00", cpa.RealizedLots.TotalNetRealizedGain.String())
	}
	if cpa.RealizedLots.ShortTermNetGain.String() != "-200.00" {
		t.Fatalf("ShortTermNetGain = %s, want -200.00", cpa.RealizedLots.ShortTermNetGain.String())
	}
	if cpa.RealizedLots.LongTermNetGain.String() != "3490.00" {
		t.Fatalf("LongTermNetGain = %s, want 3490.00", cpa.RealizedLots.LongTermNetGain.String())
	}
	if cpa.DividendsAndInterest.QualifiedDividends.String() != "412.55" ||
		cpa.DividendsAndInterest.OrdinaryDividends.String() != "87.45" ||
		cpa.DividendsAndInterest.TotalDividends.String() != "500.00" {
		t.Fatalf("dividends mismatch: %+v", cpa.DividendsAndInterest)
	}
	if cpa.HSAShoebox.TaxYearReimbursed.String() != "400.00" ||
		cpa.HSAShoebox.TaxYearIncurred.String() != "850.25" ||
		cpa.HSAShoebox.CumulativeUnreimbursedAsOf.String() != "1650.25" {
		t.Fatalf("HSA mismatch: %+v", cpa.HSAShoebox)
	}
	assertStrictPacketHTML(t, "cpa-worked-case-1", env.Result.HTML)
	for _, want := range []string{"before wash-sale adjustments", "$3,290.00", "$1,650.25", "$412.55"} {
		if !strings.Contains(env.Result.HTML, want) {
			t.Errorf("CPA HTML missing %q", want)
		}
	}
}

func TestPacketCLIWorkedCase2SpouseKnownZeroVsUnvalued(t *testing.T) {
	h, dbTarget := newPacketTestHousehold(t)
	ctx := context.Background()

	if _, err := h.SetOpeningCash(ctx, "2026-06-01", cliCPAUSD(t, "12500.00"), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Joint Brokerage",
			Owners:      []string{"Alice"},
			Kind:        "brokerage",
			Institution: "Vanguard",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(cliCPAUSD(t, "100000.00")),
			Holdings:    []planning.InvestmentHolding{{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: cliCPAUSD(t, "100000.00")}},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	apr := 0.06
	term := 360
	pi := cliCPAUSD(t, "1500.00")
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                 "home-mortgage",
		Date:               "2020-05-01",
		Principal:          cliCPAUSD(t, "200000.00"),
		DefaultAPR:         &apr,
		OriginalTermMonths: &term,
		MonthlyPI:          &pi,
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             cliCPAUSD(t, "400000.00"),
			LenderLoanID:              "home-mortgage",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	zeroVal := planning.USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "vehicle",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: &zeroVal,
			ValuedAsOf:   "2026-06-15",
		},
		EffectiveAt: "2026-06-15",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	envOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", "spouse", "--as-of", "2026-06-15", "--from-date", "2026-05-31")
	if err != nil {
		t.Fatalf("planfi --json packet spouse: %v", err)
	}
	var env packetJSONEnvelope
	if err := json.Unmarshal([]byte(envOut), &env); err != nil {
		t.Fatalf("unmarshal spouse envelope: %v", err)
	}
	if !env.OK || env.Result.Spouse == nil {
		t.Fatalf("expected ok spouse result")
	}
	if env.Result.Completeness.Complete {
		t.Fatal("expected Complete=false when home market value is omitted")
	}
	if !slices.Contains(env.Result.Completeness.MissingInputs, "property:home") {
		t.Fatalf("MissingInputs = %v, want property:home", env.Result.Completeness.MissingInputs)
	}
	assertStrictPacketHTML(t, "spouse-worked-case-2A", env.Result.HTML)
	if !strings.Contains(env.Result.HTML, "$0.00") {
		t.Error("Spouse HTML missing literal $0.00 for known-zero vehicle")
	}
	if !strings.Contains(env.Result.HTML, "Unavailable") {
		t.Error("Spouse HTML missing Unavailable for unvalued home")
	}
	if strings.Contains(env.Result.HTML, "$400,000.00") {
		t.Error("Spouse HTML leaked purchase price $400,000.00 as market value")
	}
}

func seedWorkedCase3CanaryHousehold(t *testing.T) (*planning.Household, string) {
	t.Helper()
	h, dbTarget := newPacketTestHousehold(t)
	ctx := context.Background()

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alice): %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob Example"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(bob): %v", err)
	}
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		Payload: planning.EstateInstrument{
			ID:          "med-poa-canary",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveEstateInstrument(med-poa-canary): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-med-poa",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_MED_POA_DIRECTIVE",
			URI:           "file:///synthetic/vault/CANARY_LOCAL_URI.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2025-01-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(med-poa): %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-1040",
			Kind:          planning.DocumentKind1040,
			TaxYear:       2025,
			Title:         "2025 Federal Tax Return",
			URI:           "file:///synthetic/vault/CANARY_LOCAL_URI_1040.pdf",
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2026-04-10",
		},
		EffectiveAt: "2026-04-10",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(1040): %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-05-12",
		Amount:      cliCPAUSD(t, "-42.19"),
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Main Street Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-01-01",
			PrimaryResidenceStartDate: "2020-01-01",
			PrimaryResidenceEndDate:   "2030-01-01",
			PurchasePrice:             cliCPAUSD(t, "500000.00"),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	autopay := true
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "util-power",
		Kind:      planning.Expense,
		Name:      "Electric Utility",
		Frequency: planning.Monthly,
		StartDate: "2025-01-10",
		Category:  "utilities",
		Amount:    cliCPAUSD(t, "150.00"),
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "home",
			Provider:           "Example Power Co",
			AccountNumberLast4: "7391",
			Autopay:            &autopay,
			PaymentMethodRef:   "account:checking-main",
			PortalURL:          "https://CANARY-UTIL.example/pay",
			Notes:              "CANARY_BILL_NOTE",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry(util-power): %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:                "pol-life",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "Example Life",
			PolicyNumber:      "CANARY_POL_44210",
			EmployerSponsored: false,
			OwnerEntityID:     "alice",
			InsuredEntityID:   "alice",
			CoverageAmount:    cliCPAUSD(t, "1000000.00"),
			Deductible:        cliCPAUSD(t, "0.00"),
			AnnualPremium:     cliCPAUSD(t, "1200.00"),
			RenewalDate:       "2027-01-01",
			TermEndDate:       "2036-01-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:    "adv-cpa",
			Role:  planning.AdvisorRoleCPA,
			Name:  "Pat Accountant",
			Firm:  "Example Tax LLP",
			Email: "pat@example.test",
			Notes: "CANARY_ADVISOR_PRIVATE_NOTE",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact(cpa): %v", err)
	}
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:    "adv-estate",
			Role:  planning.AdvisorRoleEstateAttorney,
			Name:  "Morgan Counsel",
			Firm:  "Example Law LLP",
			Email: "morgan@example.test",
			Notes: "CANARY_ADVISOR_PRIVATE_NOTE",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact(estate): %v", err)
	}
	val := cliCPAUSD(t, "15000.00")
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "gold-coins",
			Kind:         planning.OtherAssetCollectible,
			Name:         "Family Keepsakes",
			ValuationUSD: &val,
			ValuedAsOf:   "2026-06-15",
			CustodyNote:  "CANARY_CUSTODY_SAFE_LOCATION",
		},
		EffectiveAt: "2026-06-15",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	return h, dbTarget
}

func TestPacketCLIWorkedCase3ZeroLeakageAndZeroExistenceOracle(t *testing.T) {
	h, dbTarget := seedWorkedCase3CanaryHousehold(t)

	// 1. CPA packet (default scope: cpa) must leak 0 bytes of any forbidden canary across HTML and JSON.
	cpaEnvOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15")
	if err != nil {
		t.Fatalf("planfi --json packet cpa: %v", err)
	}
	cpaForbidden := []string{
		"CANARY_MED_POA",
		"med-poa-canary",
		"CANARY_LOCAL_URI",
		"CANARY_CARD_SWIPE",
		"canary-fitid-999",
		"canary-acct-8842",
		"7391",
		"CANARY-UTIL",
		"CANARY_BILL_NOTE",
		"CANARY_POL_44210",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY",
	}
	for _, needle := range cpaForbidden {
		if strings.Contains(cpaEnvOut, needle) {
			t.Errorf("CPA packet leaked forbidden canary %q", needle)
		}
	}

	// Zero-existence-oracle: adding 2 more med_poa instruments + 2 medical POA docs yields byte-identical CPA output & digest.
	ctx := context.Background()
	for _, id := range []string{"med-poa-oracle-1", "med-poa-oracle-2"} {
		if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
			Payload: planning.EstateInstrument{
				ID:          id,
				Kind:        planning.EstateInstrumentMedPOA,
				SubjectRefs: []planning.AssetRef{"entity:alice"},
				Appointments: []planning.EstateAppointment{
					{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
				},
			},
			EffectiveAt: "2026-01-01",
		}); err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", id, err)
		}
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			Payload: planning.DocumentRef{
				ID:            "doc-" + id,
				Kind:          planning.DocumentKindPOA,
				POAType:       planning.POATypeMedical,
				Title:         "CANARY_MED_POA_EXTRA_" + id,
				URI:           "file:///synthetic/CANARY_LOCAL_URI_" + id + ".pdf",
				SHA256:        strings.Repeat("d", 64),
				EffectiveDate: "2026-01-01",
				LinkedRefs:    []planning.AssetRef{"entity:alice"},
			},
			EffectiveAt: "2026-01-01",
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", id, err)
		}
	}
	cpaEnvAfter, err := runPacketArgs("--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15")
	if err != nil {
		t.Fatalf("planfi --json packet cpa (after med_poa): %v", err)
	}
	if cpaEnvOut != cpaEnvAfter {
		t.Fatal("CPA CLI packet violated zero-existence-oracle after adding excluded med_poa records")
	}

	// 2. Estate packet (default scope: estate_attorney) omits bank/utility/policyNumber/URI/notes/custody while retaining med_poa.
	estateEnvOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", "estate", "--as-of", "2026-06-15")
	if err != nil {
		t.Fatalf("planfi --json packet estate: %v", err)
	}
	for _, needle := range []string{
		"CANARY_CARD_SWIPE",
		"canary-fitid-999",
		"canary-acct-8842",
		"7391",
		"CANARY-UTIL",
		"CANARY_POL_44210",
		"CANARY_LOCAL_URI",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY",
	} {
		if strings.Contains(estateEnvOut, needle) {
			t.Errorf("estate packet leaked forbidden canary %q", needle)
		}
	}
	if !strings.Contains(estateEnvOut, "med-poa-canary") {
		t.Error("estate packet under estate_attorney should retain med-poa-canary")
	}

	// 3. Continuity packet (default scope: executor) omits swipes/FITID/URI/advisor notes while retaining policyNumber, custodyNote, last4, and escaped-text portalUrl.
	contEnvOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", "continuity", "--as-of", "2026-06-15")
	if err != nil {
		t.Fatalf("planfi --json packet continuity: %v", err)
	}
	for _, needle := range []string{
		"CANARY_CARD_SWIPE",
		"canary-fitid-999",
		"CANARY_LOCAL_URI",
		"CANARY_ADVISOR_PRIVATE_NOTE",
	} {
		if strings.Contains(contEnvOut, needle) {
			t.Errorf("continuity packet leaked forbidden canary %q", needle)
		}
	}
	var contEnv packetJSONEnvelope
	if err := json.Unmarshal([]byte(contEnvOut), &contEnv); err != nil {
		t.Fatalf("decode continuity envelope: %v", err)
	}
	for _, want := range []string{"CANARY_POL_44210", "CANARY_CUSTODY_SAFE_LOCATION", "7391", "<code>https://CANARY-UTIL.example/pay</code>"} {
		if !strings.Contains(contEnv.Result.HTML, want) {
			t.Errorf("continuity HTML missing expected executor field %q", want)
		}
	}
	if strings.Contains(strings.ToLower(contEnv.Result.HTML), "href=") {
		t.Error("continuity HTML must never render portalUrl as an href link")
	}

	// 4. Explicit --scope insurance_broker on ownership SVG & HTML leaks zero forbidden fields.
	brokerEnvOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", "ownership", "--as-of", "2026-06-15", "--scope", "insurance_broker")
	if err != nil {
		t.Fatalf("planfi --json packet ownership --scope insurance_broker: %v", err)
	}
	for _, needle := range []string{
		"CANARY_POL_44210",
		"7391",
		"canary-acct-8842",
		"canary-fitid-999",
		"CANARY-UTIL",
		"CANARY_LOCAL_URI",
		"CANARY_MED_POA",
		"CANARY_CARD_SWIPE",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY",
	} {
		if strings.Contains(brokerEnvOut, needle) {
			t.Errorf("insurance_broker projection leaked forbidden canary %q", needle)
		}
	}
}

func TestPacketCLIWorkedCase4CSPAndXSSNegativeControl(t *testing.T) {
	h, dbTarget := newPacketTestHousehold(t)
	ctx := context.Background()

	xssScript := `<script>alert(1)</script>`
	xssAttr := `" onmouseover="x`
	xssSVG := `</svg><script>alert(2)</script>`
	xssJS := `javascript:alert(3)`

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice " + xssScript + " " + xssAttr},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alice): %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "family-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Trust " + xssSVG},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(family-trust): %v", err)
	}
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		Payload: planning.EstateInstrument{
			ID:          "rev-trust",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:family-trust"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:alice", Priority: 1},
			},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveEstateInstrument: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Home " + xssSVG,
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2021-01-01",
			PrimaryResidenceStartDate: "2021-01-01",
			PrimaryResidenceEndDate:   "2031-01-01",
			PurchasePrice:             cliCPAUSD(t, "400000.00"),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	autopay := true
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "util-xss",
		Kind:      planning.Expense,
		Name:      "Power " + xssAttr,
		Frequency: planning.Monthly,
		StartDate: "2025-01-05",
		Category:  "utilities",
		Amount:    cliCPAUSD(t, "100.00"),
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID: "home",
			Provider:         "Utility " + xssScript + " " + xssJS,
			Autopay:          &autopay,
			PortalURL:        `https://example.test/pay?q="onmouseover="x&s=<script>alert(1)</script>`,
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:                "pol-xss",
			Kind:              planning.InsurancePolicyHome,
			Carrier:           "Carrier " + xssSVG,
			PolicyNumber:      "POL-XSS",
			EmployerSponsored: false,
			OwnerEntityID:     "alice",
			InsuredEntityID:   "alice",
			LinkedAssetRef:    "property:home",
			CoverageAmount:    cliCPAUSD(t, "500000.00"),
			Deductible:        cliCPAUSD(t, "1000.00"),
			AnnualPremium:     cliCPAUSD(t, "1800.00"),
			RenewalDate:       "2027-01-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-xss",
			Kind:          planning.DocumentKindDeed,
			Title:         "Deed " + xssScript,
			URI:           "file:///synthetic/vault/deed-xss.pdf",
			SHA256:        strings.Repeat("e", 64),
			EffectiveDate: "2025-01-01",
			LinkedRefs:    []planning.AssetRef{"property:home"},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:   "adv-xss",
			Role: planning.AdvisorRoleEstateAttorney,
			Name: "Counsel " + xssAttr,
			Firm: "Firm " + xssSVG,
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact: %v", err)
	}
	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		Payload: planning.DecisionRecord{
			ID:             "dec-xss",
			Title:          "Decision " + xssScript,
			Category:       planning.DecisionCategoryTax,
			Status:         planning.DecisionStatusProposed,
			SnapshotDigest: state.Digest,
			Summary:        "Summary " + xssAttr,
			Rationale:      "Rationale " + xssSVG,
			Alternatives:   []planning.DecisionAlternative{},
			ApprovedBy:     []string{},
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveDecisionRecord: %v", err)
	}

	for _, kind := range planning.AllPacketKinds() {
		htmlOut, err := runPacketArgs("--db", dbTarget, "packet", string(kind), "--as-of", "2026-06-15", "--scope", "full")
		if err != nil {
			t.Fatalf("packet %s html XSS run failed: %v", kind, err)
		}
		if !strings.Contains(htmlOut, wantSpouseStrictCSP) {
			t.Errorf("%s HTML missing exact strict CSP meta tag", kind)
		}
		lower := strings.ToLower(htmlOut)
		if strings.Contains(lower, "<script") {
			t.Errorf("%s HTML contains unescaped <script tag", kind)
		}
		if strings.Contains(lower, "<foreignobject") {
			t.Errorf("%s HTML contains forbidden <foreignObject>", kind)
		}
		if strings.Contains(lower, `href="javascript:`) || strings.Contains(lower, "href='javascript:") {
			t.Errorf("%s HTML contains forbidden javascript: href", kind)
		}
		for _, tag := range htmlTagRe.FindAllString(htmlOut, -1) {
			if htmlEventAttrRe.MatchString(tag) {
				t.Errorf("%s HTML tag contains inline event handler: %s", kind, tag)
			}
			if strings.Contains(strings.ToLower(tag), "href=") || strings.Contains(strings.ToLower(tag), "src=") {
				t.Errorf("%s HTML tag contains forbidden href/src attribute: %s", kind, tag)
			}
		}
	}

	for _, kind := range []planning.PacketKind{planning.PacketKindOwnership, planning.PacketKindEstate} {
		svgOut, err := runPacketArgs("--db", dbTarget, "packet", string(kind), "--as-of", "2026-06-15", "--format", "svg", "--scope", "full")
		if err != nil {
			t.Fatalf("packet %s svg XSS run failed: %v", kind, err)
		}
		assertValidStandaloneSVG(t, string(kind)+"-xss-svg", svgOut)
	}
}

func TestPacketCLISQLiteReadOnlyNoMutationAndMissingDB(t *testing.T) {
	requireSQLite(t)

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "household.sqlite")
	h, err := planning.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("planning.Open: %v", err)
	}
	if _, err := h.SetOpeningCash(context.Background(), "2026-06-01", cliCPAUSD(t, "5000.00"), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile before: %v", err)
	}

	for _, kind := range planning.AllPacketKinds() {
		if _, err := runPacketArgs("--db", dbPath, "packet", string(kind), "--as-of", "2026-06-15"); err != nil {
			t.Fatalf("SQLite OpenReadOnly packet %s failed: %v", kind, err)
		}
	}

	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile after: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("planfi packet mutated SQLite database bytes")
	}
	for _, sidecar := range []string{dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(sidecar); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("planfi packet created unexpected SQLite sidecar %s", sidecar)
		}
	}

	missingDB := filepath.Join(dir, "does-not-exist.sqlite")
	if _, err := runPacketArgs("--db", missingDB, "packet", "spouse", "--as-of", "2026-06-15"); err == nil {
		t.Fatal("expected error for missing SQLite DB")
	}
	if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("planfi packet auto-created missing SQLite file %s", missingDB)
	}
}

func TestPacketCLIStrictDecimalTaxYear(t *testing.T) {
	_, dbTarget := newPacketTestHousehold(t)

	// Valid 4-digit decimal tax year succeeds and preserves exact TaxYear.
	envOut, err := runPacketArgs("--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "2025")
	if err != nil {
		t.Fatalf("valid decimal --tax-year 2025 failed: %v", err)
	}
	var env packetJSONEnvelope
	if err := json.Unmarshal([]byte(envOut), &env); err != nil {
		t.Fatalf("decode valid tax-year envelope: %v", err)
	}
	if !env.OK || env.Result.CPA == nil || env.Result.CPA.TaxYear != 2025 {
		t.Fatalf("unexpected CPA TaxYear: ok=%v cpa=%+v", env.OK, env.Result.CPA)
	}

	// Octal and hex encodings that numerically equal 2025 must fail closed at /taxYear.
	for _, rawYear := range []string{"03751", "0o3751", "0x7e9", "0X7E9", "0b11111101001"} {
		t.Run("reject_"+rawYear, func(t *testing.T) {
			raw, err := runPacketArgs("--json", "--db", dbTarget, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", rawYear)
			if err == nil {
				t.Fatalf("expected nondecimal --tax-year %q to fail, got:\n%s", rawYear, raw)
			}
			var errEnv packetJSONEnvelope
			if uerr := json.Unmarshal([]byte(raw), &errEnv); uerr != nil {
				t.Fatalf("decode error envelope: %v\nraw=%s", uerr, raw)
			}
			if errEnv.OK || errEnv.Error == nil || errEnv.Error.Code != "invalid_input" || errEnv.Error.Pointer != "/taxYear" {
				t.Fatalf("unexpected error envelope for %q: %+v", rawYear, errEnv)
			}
		})
	}
}

func TestPacketCLIEmptyExplicitDBDoesNotFallbackToEnv(t *testing.T) {
	h, envDBTarget := newPacketTestHousehold(t)
	if _, err := h.SaveHouseholdEntity(context.Background(), planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "env-canary", Kind: planning.HouseholdEntityPerson, DisplayName: "ENV_CANARY_PERSON"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	t.Setenv("PLANFI_DB", envDBTarget)

	// Sanity check: omitting --db uses PLANFI_DB.
	okOut, err := runPacketArgs("packet", "ownership", "--as-of", "2026-06-15")
	if err != nil {
		t.Fatalf("expected PLANFI_DB fallback when --db is omitted, got: %v", err)
	}
	if !strings.Contains(okOut, "ENV_CANARY_PERSON") {
		t.Fatal("expected omitted --db run to read populated PLANFI_DB household")
	}

	outFile := filepath.Join(t.TempDir(), "should-not-exist.html")
	emptyDBCases := []struct {
		name string
		args []string
	}{
		{name: "subcommand_equals_empty", args: []string{"packet", "ownership", "--as-of", "2026-06-15", "--db=", "--out", outFile}},
		{name: "subcommand_space_empty", args: []string{"packet", "ownership", "--as-of", "2026-06-15", "--db", "", "--out", outFile}},
		{name: "subcommand_before_kind_empty", args: []string{"packet", "--db=", "ownership", "--as-of", "2026-06-15", "--out", outFile}},
		{name: "subcommand_whitespace", args: []string{"packet", "ownership", "--as-of", "2026-06-15", "--db=   ", "--out", outFile}},
		{name: "top_level_equals_empty", args: []string{"--db=", "packet", "ownership", "--as-of", "2026-06-15", "--out", outFile}},
		{name: "top_level_space_empty", args: []string{"--db", "", "packet", "ownership", "--as-of", "2026-06-15", "--out", outFile}},
		{name: "top_level_valid_subcommand_empty", args: []string{"--db", envDBTarget, "packet", "ownership", "--as-of", "2026-06-15", "--db=", "--out", outFile}},
	}

	for _, tc := range emptyDBCases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runPacketArgs(tc.args...)
			if err == nil {
				t.Fatalf("expected error for %v, got output:\n%s", tc.args, out)
			}
			if out != "" {
				t.Fatalf("expected no packet output for %v, got:\n%s", tc.args, out)
			}
			if strings.Contains(out, "ENV_CANARY_PERSON") {
				t.Fatalf("explicit empty --db leaked PLANFI_DB household")
			}
			if _, statErr := os.Stat(outFile); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("expected no --out file to be written on empty --db error, statErr=%v", statErr)
			}
		})
	}

	t.Run("json_mode_subcommand_empty", func(t *testing.T) {
		raw, err := runPacketArgs("--json", "packet", "ownership", "--as-of", "2026-06-15", "--db=")
		if err == nil {
			t.Fatalf("expected error in --json mode for --db=, got:\n%s", raw)
		}
		if strings.Contains(raw, "ENV_CANARY_PERSON") {
			t.Fatal("JSON error output leaked PLANFI_DB household")
		}
		var errEnv packetJSONEnvelope
		if uerr := json.Unmarshal([]byte(raw), &errEnv); uerr != nil {
			t.Fatalf("decode error envelope: %v\nraw=%s", uerr, raw)
		}
		if errEnv.OK || errEnv.Error == nil || errEnv.Error.Code != "invalid_input" {
			t.Fatalf("unexpected error envelope: %+v", errEnv)
		}
	})
}

func TestPacketCLIRefusesOverwritingSourceSQLiteAndSidecars(t *testing.T) {
	requireSQLite(t)

	root := t.TempDir()
	dir := filepath.Join(root, "store")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	dbPath := filepath.Join(dir, "household.sqlite")
	ctx := context.Background()

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("planning.Open: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", cliCPAUSD(t, "5432.10"), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Synthetic"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile before: %v", err)
	}
	if !bytes.HasPrefix(beforeBytes, []byte("SQLite format 3\x00")) {
		t.Fatalf("expected SQLite header before test")
	}

	type collisionCase struct {
		name   string
		dbArg  string
		out    string
		force  bool
		useEnv bool
	}
	cases := []collisionCase{
		{name: "exact_db_with_force", dbArg: dbPath, out: dbPath, force: true},
		{name: "uncleaned_equivalent_path_with_force", dbArg: dbPath, out: filepath.Join(dir, "nested", "..", "household.sqlite"), force: true},
		{name: "env_db_with_force", out: dbPath, force: true, useEnv: true},
		{name: "journal_without_force", dbArg: dbPath, out: dbPath + "-journal", force: false},
		{name: "journal_with_force", dbArg: dbPath, out: dbPath + "-journal", force: true},
		{name: "wal_without_force", dbArg: dbPath, out: dbPath + "-wal", force: false},
		{name: "wal_with_force", dbArg: dbPath, out: dbPath + "-wal", force: true},
		{name: "shm_without_force", dbArg: dbPath, out: dbPath + "-shm", force: false},
		{name: "shm_with_force", dbArg: dbPath, out: dbPath + "-shm", force: true},
	}

	if runtime.GOOS != "windows" {
		dbSymlink := filepath.Join(root, "db-link.sqlite")
		if err := os.Symlink(dbPath, dbSymlink); err != nil {
			t.Fatalf("Symlink db: %v", err)
		}
		dirSymlink := filepath.Join(root, "store-link")
		if err := os.Symlink(dir, dirSymlink); err != nil {
			t.Fatalf("Symlink dir: %v", err)
		}
		hardLink := filepath.Join(dir, "hardlink.sqlite")
		if err := os.Link(dbPath, hardLink); err != nil {
			t.Fatalf("Link hardlink: %v", err)
		}
		cases = append(cases,
			collisionCase{name: "symlink_out_to_db_with_force", dbArg: dbPath, out: dbSymlink, force: true},
			collisionCase{name: "symlink_db_to_real_out_with_force", dbArg: dbSymlink, out: dbPath, force: true},
			collisionCase{name: "symlink_db_to_symlink_wal_with_force", dbArg: dbSymlink, out: dbSymlink + "-wal", force: true},
			collisionCase{name: "symlink_dir_to_db_with_force", dbArg: dbPath, out: filepath.Join(dirSymlink, "household.sqlite"), force: true},
			collisionCase{name: "symlink_dir_to_wal_without_force", dbArg: dbPath, out: filepath.Join(dirSymlink, "household.sqlite-wal"), force: false},
			collisionCase{name: "symlink_dir_to_journal_with_force", dbArg: dbPath, out: filepath.Join(dirSymlink, "household.sqlite-journal"), force: true},
			collisionCase{name: "hardlink_to_db_with_force", dbArg: dbPath, out: hardLink, force: true},
		)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"--json"}
			if tc.useEnv {
				t.Setenv("PLANFI_DB", dbPath)
			} else {
				args = append(args, "--db", tc.dbArg)
			}
			args = append(args, "packet", "ownership", "--as-of", "2026-06-15", "--out", tc.out)
			if tc.force {
				args = append(args, "--force")
			}
			raw, err := runPacketArgs(args...)
			if err == nil {
				t.Fatalf("expected error targeting source SQLite/sidecar %q, got:\n%s", tc.out, raw)
			}
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			var errEnv packetJSONEnvelope
			if uerr := json.Unmarshal([]byte(raw), &errEnv); uerr != nil {
				t.Fatalf("decode error envelope: %v\nraw=%s", uerr, raw)
			}
			if errEnv.OK || errEnv.Error == nil || errEnv.Error.Code != "invalid_input" || errEnv.Error.Pointer != "/out" {
				t.Fatalf("unexpected error envelope: %+v", errEnv)
			}
		})
	}

	// Relative path equivalence from inside the database directory must also be rejected.
	t.Run("relative_path_with_force", func(t *testing.T) {
		t.Chdir(dir)
		for _, relOut := range []string{"household.sqlite", "./household.sqlite", "./household.sqlite-wal", "household.sqlite-journal", "household.sqlite-shm"} {
			if _, err := runPacketArgs("--db", dbPath, "packet", "ownership", "--as-of", "2026-06-15", "--out", relOut, "--force"); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for relative --out %q, got %v", relOut, err)
			}
		}
	})

	// Verify DB bytes remain unchanged, no sidecars were created, and original synthetic records still open cleanly.
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile after: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("source SQLite household bytes were modified after rejected --out attempts")
	}
	for _, sidecar := range []string{dbPath + "-journal", dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(sidecar); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected sidecar file created at %s", sidecar)
		}
	}
	reopened, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("re-open synthetic household after rejected writes: %v", err)
	}
	defer reopened.Close()
	entity, err := reopened.GetHouseholdEntity(ctx, "alice")
	if err != nil {
		t.Fatalf("GetHouseholdEntity(alice): %v", err)
	}
	if entity.Payload.DisplayName != "Alice Synthetic" {
		t.Fatalf("entity DisplayName = %q, want Alice Synthetic", entity.Payload.DisplayName)
	}
	month, err := reopened.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatalf("MonthlyBudget(2026-06): %v", err)
	}
	if opening, known := month.Opening.Value(); !known || opening.String() != "5432.10" {
		t.Fatalf("Opening = (%s, known=%v), want known 5432.10", opening.String(), known)
	}

	// Exporting to a genuinely distinct sibling file still succeeds cleanly.
	safeOut := dbPath + ".html"
	if _, err := runPacketArgs("--db", dbPath, "packet", "ownership", "--as-of", "2026-06-15", "--out", safeOut, "--force"); err != nil {
		t.Fatalf("expected distinct sibling output %s to succeed, got: %v", safeOut, err)
	}
	safeBytes, err := os.ReadFile(safeOut)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", safeOut, err)
	}
	assertStrictPacketHTML(t, "safe-sibling-out", string(safeBytes))
}
