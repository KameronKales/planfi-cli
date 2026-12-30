package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func writeTempVisibilityPolicyFile(t *testing.T, name string, raw []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", p, err)
	}
	return p
}

func TestPacketCLIVisibilityPolicyAllFiveKindsJSONHTMLAndSVG(t *testing.T) {
	_, dbTarget := seedWorkedCase3CanaryHousehold(t)
	asOf := "2026-06-15"

	policy := planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeFull,
		DenyAssetRefs: []planning.AssetRef{
			"policy:pol-life",
			"doc:doc-med-poa",
		},
		DenyFieldGroups: []planning.VisibilityFieldGroup{
			planning.VisibilityFieldDocumentURI,
			planning.VisibilityFieldAdvisorNotes,
			planning.VisibilityFieldOtherAssetCustodyNote,
			planning.VisibilityFieldObligationNotes,
			planning.VisibilityFieldPropertyUtilities,
		},
		TaxYears: []int{2025, 2026},
	}
	compiled, err := planning.CompileVisibilityPolicy(policy)
	if err != nil {
		t.Fatalf("CompileVisibilityPolicy: %v", err)
	}
	policyBytes, err := json.Marshal(policy)
	if err != nil {
		t.Fatalf("json.Marshal(policy): %v", err)
	}
	policyPath := writeTempVisibilityPolicyFile(t, "custom-policy.json", policyBytes)

	forbidden := []string{
		"CANARY_MED_POA_DIRECTIVE",
		"CANARY_LOCAL_URI.pdf",
		"CANARY_LOCAL_URI_1040.pdf",
		"CANARY_POL_44210",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY_SAFE_LOCATION",
		"CANARY_BILL_NOTE",
		"CANARY_CARD_SWIPE_PHARMACY",
		"CANARY-UTIL",
	}

	for _, kind := range planning.AllPacketKinds() {
		formats := []planning.PacketFormat{planning.PacketFormatJSON, planning.PacketFormatHTML}
		if kind.SupportsSVG() {
			formats = append(formats, planning.PacketFormatSVG)
		}
		for _, format := range formats {
			t.Run(string(kind)+"/"+string(format), func(t *testing.T) {
				args := []string{
					"--db", dbTarget,
					"--json",
					"packet", string(kind),
					"--as-of", asOf,
					"--format", string(format),
					"--visibility-policy", policyPath,
				}
				if kind == planning.PacketKindCPA {
					args = append(args, "--tax-year", "2026")
				}
				out, err := runPacketArgs(args...)
				if err != nil {
					t.Fatalf("runPacketArgs(%v): %v\nout=%s", args, err, out)
				}
				var env packetJSONEnvelope
				if err := json.Unmarshal([]byte(out), &env); err != nil {
					t.Fatalf("Unmarshal envelope: %v\nout=%s", err, out)
				}
				if !env.OK {
					t.Fatalf("envelope not OK: %+v", env.Error)
				}
				if env.Result.ScopeMeta.ViewScope != planning.ViewScopeCustom {
					t.Errorf("ScopeMeta.ViewScope = %q, want custom", env.Result.ScopeMeta.ViewScope)
				}
				if env.Result.ScopeMeta.PolicyDigest != compiled.Digest() {
					t.Errorf("ScopeMeta.PolicyDigest = %q, want %q", env.Result.ScopeMeta.PolicyDigest, compiled.Digest())
				}
				for _, bad := range forbidden {
					if strings.Contains(out, bad) {
						t.Errorf("%s/%s JSON envelope leaked %q", kind, format, bad)
					}
				}
				switch format {
				case planning.PacketFormatHTML:
					assertStrictPacketHTML(t, string(kind)+"/custom", env.Result.HTML)
					if !strings.Contains(env.Result.HTML, "custom") {
						t.Errorf("%s/html did not display custom scope", kind)
					}
					for _, bad := range forbidden {
						if strings.Contains(env.Result.HTML, bad) {
							t.Errorf("%s/html leaked %q", kind, bad)
						}
					}
				case planning.PacketFormatSVG:
					assertValidStandaloneSVG(t, string(kind)+"/custom", env.Result.SVG)
					for _, bad := range forbidden {
						if strings.Contains(env.Result.SVG, bad) {
							t.Errorf("%s/svg leaked %q", kind, bad)
						}
					}
				}
			})
		}
	}

	t.Run("flag before kind with policy file named verify-bundle does not trigger bundle verify mode", func(t *testing.T) {
		trickyPath := writeTempVisibilityPolicyFile(t, "verify-bundle", policyBytes)
		out, err := runPacketArgs(
			"--db", dbTarget,
			"--json",
			"packet",
			"--visibility-policy", trickyPath,
			"continuity",
			"--as-of", asOf,
			"--format", "json",
		)
		if err != nil {
			t.Fatalf("runPacketArgs with verify-bundle policy filename: %v\nout=%s", err, out)
		}
		var env packetJSONEnvelope
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("Unmarshal envelope: %v", err)
		}
		if !env.OK || env.Result.Kind != planning.PacketKindContinuity || env.Result.ScopeMeta.ViewScope != planning.ViewScopeCustom {
			t.Fatalf("unexpected envelope: ok=%v kind=%q scope=%q", env.OK, env.Result.Kind, env.Result.ScopeMeta.ViewScope)
		}
	})

	t.Run("help output documents --visibility-policy", func(t *testing.T) {
		out, err := runPacketArgs("packet", "--help")
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("packet --help: got err=%v, want flag.ErrHelp", err)
		}
		if !strings.Contains(out, "--visibility-policy") {
			t.Fatalf("packet help output missing --visibility-policy:\n%s", out)
		}
	})

	t.Run("custom policy HTML never displays misleading unredacted full scope banner", func(t *testing.T) {
		fieldOnlyPolicy := planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			DenyFieldGroups: []planning.VisibilityFieldGroup{
				planning.VisibilityFieldDocumentURI,
				planning.VisibilityFieldPropertyUtilities,
			},
		}
		fieldOnlyBytes, err := json.Marshal(fieldOnlyPolicy)
		if err != nil {
			t.Fatalf("Marshal fieldOnlyPolicy: %v", err)
		}
		fieldOnlyPath := writeTempVisibilityPolicyFile(t, "field-only.json", fieldOnlyBytes)

		for _, kind := range []planning.PacketKind{
			planning.PacketKindContinuity,
			planning.PacketKindOwnership,
			planning.PacketKindEstate,
			planning.PacketKindCPA,
		} {
			args := []string{
				"--db", dbTarget,
				"--json",
				"packet", string(kind),
				"--as-of", asOf,
				"--format", "html",
				"--visibility-policy", fieldOnlyPath,
			}
			if kind == planning.PacketKindCPA {
				args = append(args, "--tax-year", "2026")
			}
			out, err := runPacketArgs(args...)
			if err != nil {
				t.Fatalf("runPacketArgs(%s): %v\nout=%s", kind, err, out)
			}
			var env packetJSONEnvelope
			if err := json.Unmarshal([]byte(out), &env); err != nil {
				t.Fatalf("Unmarshal(%s): %v", kind, err)
			}
			assertStrictPacketHTML(t, string(kind)+"/field-only", env.Result.HTML)
			lowerHTML := strings.ToLower(env.Result.HTML)
			if strings.Contains(lowerHTML, "unredacted full scope") || strings.Contains(lowerHTML, "unrestricted full household scope") || strings.Contains(lowerHTML, "none (full household scope)") {
				t.Errorf("%s/html displayed misleading full-scope banner for custom policy", kind)
			}
			if len(env.Result.ScopeMeta.PolicyOmittedDomains) == 0 && !strings.Contains(lowerHTML, "custom visibility policy active") {
				t.Errorf("%s/html missing custom visibility policy banner when PolicyOmittedDomains is empty", kind)
			}
			if len(env.Result.ScopeMeta.PolicyOmittedDomains) > 0 && !strings.Contains(env.Result.HTML, env.Result.ScopeMeta.PolicyOmittedDomains[0]) {
				t.Errorf("%s/html missing policy-omitted token %q", kind, env.Result.ScopeMeta.PolicyOmittedDomains[0])
			}
		}

		// Also verify the empty-PolicyOmittedDomains branch directly for a custom policy
		// (e.g., denying a graph edge kind that does not emit a domain-level omission token).
		edgeOnlyPolicy := planning.VisibilityPolicy{
			SchemaVersion:      planning.VisibilityPolicySchemaVersion,
			BaseScope:          planning.ViewScopeFull,
			DenyFieldGroups:    []planning.VisibilityFieldGroup{planning.VisibilityFieldPropertyUtilities},
			DenyGraphEdgeKinds: []planning.GraphEdgeKind{planning.GraphEdgeTrustFunding},
		}
		// Render OwnershipPacket with explicit empty PolicyOmittedDomains under custom scope.
		compiledEdge, err := planning.CompileVisibilityPolicy(edgeOnlyPolicy)
		if err != nil {
			t.Fatalf("CompileVisibilityPolicy(edgeOnly): %v", err)
		}
		meta, err := planning.NewScopeProjectionMetaForPolicy(compiledEdge)
		if err != nil {
			t.Fatalf("NewScopeProjectionMetaForPolicy: %v", err)
		}
		meta.PolicyOmittedDomains = []string{}
		var ownerBuf bytes.Buffer
		if err := RenderOwnershipPacketHTML(&ownerBuf, planning.OwnershipPacket{
			SchemaVersion: planning.OwnershipEstatePacketSchemaVersion,
			AsOf:          asOf,
			ScopeMeta:     meta,
			Graph: planning.HouseholdGraphResult{
				SchemaVersion: planning.HouseholdGraphSchemaVersion,
				AsOf:          asOf,
				ScopeMeta:     meta,
				Nodes:         []planning.GraphNode{},
				Edges:         []planning.GraphEdge{},
				HealthFlags:   []planning.GraphHealthFlag{},
			},
			Completeness: planning.GraphCompleteness{Complete: true, MissingInputs: []string{}},
		}); err != nil {
			t.Fatalf("RenderOwnershipPacketHTML(custom empty omitted): %v", err)
		}
		if !strings.Contains(strings.ToLower(ownerBuf.String()), "custom visibility policy active") {
			t.Errorf("ownership/html with custom scope and empty PolicyOmittedDomains missing custom visibility policy banner")
		}
	})

	t.Run("custom policy allowing property_utilities renders portalUrl as escaped code without href", func(t *testing.T) {
		allowUtilPolicy := planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeExecutor,
			DenyFieldGroups: []planning.VisibilityFieldGroup{
				planning.VisibilityFieldInsurancePolicyNumber,
			},
		}
		allowUtilBytes, err := json.Marshal(allowUtilPolicy)
		if err != nil {
			t.Fatalf("Marshal allowUtilPolicy: %v", err)
		}
		allowUtilPath := writeTempVisibilityPolicyFile(t, "allow-util.json", allowUtilBytes)
		out, err := runPacketArgs(
			"--db", dbTarget,
			"--json",
			"packet", "continuity",
			"--as-of", asOf,
			"--format", "html",
			"--visibility-policy", allowUtilPath,
		)
		if err != nil {
			t.Fatalf("runPacketArgs(continuity allow-util): %v\nout=%s", err, out)
		}
		var env packetJSONEnvelope
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if !strings.Contains(env.Result.HTML, "<code>https://CANARY-UTIL.example/pay</code>") {
			t.Errorf("continuity HTML missing escaped portalUrl <code> element")
		}
		if strings.Contains(strings.ToLower(env.Result.HTML), "href=") {
			t.Errorf("continuity HTML must never render portalUrl as an href link")
		}
		if strings.Contains(env.Result.HTML, "CANARY_POL_44210") {
			t.Errorf("continuity HTML leaked denied policyNumber")
		}
		sanitized := strings.ReplaceAll(env.Result.HTML, "<code>https://CANARY-UTIL.example/pay</code>", "<code>portal</code>")
		assertStrictPacketHTML(t, "continuity/custom-allow-util", sanitized)
	})

	t.Run("ops export-packet accepts inline visibilityPolicy and rejects viewScope conflict", func(t *testing.T) {
		reqBody, err := json.Marshal(planning.ExportPacketRequest{
			Kind:             planning.PacketKindEstate,
			AsOf:             asOf,
			Format:           planning.PacketFormatHTML,
			VisibilityPolicy: &policy,
		})
		if err != nil {
			t.Fatalf("Marshal ops req: %v", err)
		}
		var out bytes.Buffer
		if err := Run(context.Background(), []string{"--db", dbTarget, "--json", "ops", "export-packet"}, bytes.NewReader(reqBody), &out); err != nil {
			t.Fatalf("ops export-packet custom policy: %v\nout=%s", err, out.String())
		}
		var env packetJSONEnvelope
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("Unmarshal ops envelope: %v", err)
		}
		if !env.OK || env.Result.ScopeMeta.ViewScope != planning.ViewScopeCustom || env.Result.ScopeMeta.PolicyDigest != compiled.Digest() {
			t.Fatalf("unexpected ops result: ok=%v scopeMeta=%+v", env.OK, env.Result.ScopeMeta)
		}
		assertStrictPacketHTML(t, "ops/estate/custom", env.Result.HTML)

		conflictReq := `{"kind":"estate","asOf":"2026-06-15","viewScope":"estate_attorney","visibilityPolicy":{"schemaVersion":1,"baseScope":"estate_attorney"}}`
		var errOut bytes.Buffer
		err = Run(context.Background(), []string{"--db", dbTarget, "--json", "ops", "export-packet"}, strings.NewReader(conflictReq), &errOut)
		if err == nil {
			t.Fatal("expected error for conflicting viewScope + visibilityPolicy in ops export-packet")
		}
		var errEnv packetJSONEnvelope
		if uerr := json.Unmarshal(errOut.Bytes(), &errEnv); uerr != nil {
			t.Fatalf("Unmarshal error envelope: %v\nout=%s", uerr, errOut.String())
		}
		if errEnv.OK || errEnv.Error == nil || errEnv.Error.Pointer != "/visibilityPolicy" {
			t.Fatalf("unexpected error envelope: %+v", errEnv.Error)
		}
	})
}

func TestPacketCLIVisibilityPolicyErrorsAndFailClosed(t *testing.T) {
	_, dbTarget := seedWorkedCase3CanaryHousehold(t)
	asOf := "2026-06-15"

	validPath := writeTempVisibilityPolicyFile(t, "valid.json", []byte(`{"schemaVersion":1,"baseScope":"executor"}`))
	missingPath := filepath.Join(t.TempDir(), "does-not-exist.json")
	dirPath := t.TempDir()
	malformedPath := writeTempVisibilityPolicyFile(t, "malformed.json", []byte(`{"schemaVersion":1,`))
	unknownFieldPath := writeTempVisibilityPolicyFile(t, "unknown.json", []byte(`{"schemaVersion":1,"baseScope":"executor","extraFlag":true}`))
	badBaseScopePath := writeTempVisibilityPolicyFile(t, "bad-scope.json", []byte(`{"schemaVersion":1,"baseScope":"admin"}`))
	badSchemaVersionPath := writeTempVisibilityPolicyFile(t, "bad-ver.json", []byte(`{"schemaVersion":99,"baseScope":"executor"}`))
	outOfRangePath := writeTempVisibilityPolicyFile(t, "range.json", []byte(`{"schemaVersion":1,"baseScope":"full","effectiveRange":{"from":"2026-07-01","until":"2026-12-31"}}`))
	taxYearMismatchPath := writeTempVisibilityPolicyFile(t, "taxyear.json", []byte(`{"schemaVersion":1,"baseScope":"cpa","taxYears":[2024]}`))

	// Strictly oversized > 64 KiB file.
	oversized := bytes.Repeat([]byte(" "), planning.MaxVisibilityPolicyFileBytes+1)
	oversizedPath := writeTempVisibilityPolicyFile(t, "oversized.json", oversized)

	cases := []struct {
		name    string
		args    []string
		wantPtr string
	}{
		{
			name:    "simultaneous --scope and --visibility-policy",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--scope", "executor", "--visibility-policy", validPath},
			wantPtr: "/visibilityPolicy",
		},
		{
			name:    "empty --visibility-policy path",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", ""},
			wantPtr: "/visibilityPolicy",
		},
		{
			name:    "missing policy file",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", missingPath},
			wantPtr: "/visibilityPolicy",
		},
		{
			name:    "directory instead of regular policy file",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", dirPath},
			wantPtr: "/visibilityPolicy",
		},
		{
			name:    "oversized policy file > 64 KiB",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", oversizedPath},
			wantPtr: "/visibilityPolicy",
		},
		{
			name:    "malformed policy JSON",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", malformedPath},
			wantPtr: "/visibilityPolicy",
		},
		{
			name:    "unknown field in policy JSON",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", unknownFieldPath},
			wantPtr: "/visibilityPolicy/extraFlag",
		},
		{
			name:    "invalid baseScope in policy JSON",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", badBaseScopePath},
			wantPtr: "/visibilityPolicy/baseScope",
		},
		{
			name:    "invalid schemaVersion in policy JSON",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", badSchemaVersionPath},
			wantPtr: "/visibilityPolicy/schemaVersion",
		},
		{
			name:    "asOf outside effectiveRange",
			args:    []string{"--db", dbTarget, "--json", "packet", "continuity", "--as-of", asOf, "--visibility-policy", outOfRangePath},
			wantPtr: "/asOf",
		},
		{
			name:    "cpa taxYear outside policy taxYears",
			args:    []string{"--db", dbTarget, "--json", "packet", "cpa", "--as-of", asOf, "--tax-year", "2026", "--visibility-policy", taxYearMismatchPath},
			wantPtr: "/taxYear",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runPacketArgs(tc.args...)
			if err == nil {
				t.Fatalf("expected error, got nil; out=%s", out)
			}
			var env packetJSONEnvelope
			if uerr := json.Unmarshal([]byte(out), &env); uerr != nil {
				t.Fatalf("Unmarshal error envelope: %v\nout=%s", uerr, out)
			}
			if env.OK || env.Error == nil {
				t.Fatalf("expected error envelope, got %+v", env)
			}
			if env.Error.Pointer != tc.wantPtr {
				t.Errorf("pointer = %q, want %q; msg=%q", env.Error.Pointer, tc.wantPtr, env.Error.Message)
			}
			// Never falls back to full scope or leaks canary tokens.
			if strings.Contains(out, "CANARY_") {
				t.Errorf("error output leaked canary token: %s", out)
			}
		})
	}

	t.Run("RenderExportPacketHTML sanitizes errors for custom scope", func(t *testing.T) {
		pol := planning.VisibilityPolicy{
			SchemaVersion:   planning.VisibilityPolicySchemaVersion,
			BaseScope:       planning.ViewScopeExecutor,
			DenyFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldInsurancePolicyNumber},
		}
		compiled, err := planning.CompileVisibilityPolicy(pol)
		if err != nil {
			t.Fatalf("CompileVisibilityPolicy: %v", err)
		}
		meta, err := planning.NewScopeProjectionMetaForPolicy(compiled)
		if err != nil {
			t.Fatalf("NewScopeProjectionMetaForPolicy: %v", err)
		}
		// Trigger a RenderHouseholdGraphSVG error with a canary node ID on an ownership packet.
		res := planning.ExportPacketResult{
			SchemaVersion: planning.PacketExportSchemaVersion,
			Kind:          planning.PacketKindOwnership,
			Format:        planning.PacketFormatHTML,
			AsOf:          asOf,
			EngineVersion: "test",
			ScopeMeta:     meta,
			Ownership: &planning.OwnershipPacket{
				SchemaVersion: planning.OwnershipEstatePacketSchemaVersion,
				AsOf:          asOf,
				ScopeMeta:     meta,
				Graph: planning.HouseholdGraphResult{
					SchemaVersion: planning.HouseholdGraphSchemaVersion,
					AsOf:          asOf,
					ScopeMeta:     meta,
					Nodes: []planning.GraphNode{
						{ID: "account:CANARY_DUP_NODE_ID", Kind: planning.GraphNodeAccount},
						{ID: "account:CANARY_DUP_NODE_ID", Kind: planning.GraphNodeAccount},
					},
				},
			},
		}
		err = RenderExportPacketHTML(&res)
		if err == nil {
			t.Fatal("expected error from RenderExportPacketHTML on duplicate node IDs")
		}
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput, got %v", err)
		}
		if strings.Contains(err.Error(), "CANARY_DUP_NODE_ID") {
			t.Fatalf("RenderExportPacketHTML leaked canary node ID under custom scope: %v", err)
		}
	})
}

func TestPacketCLISixPresetBitForBitParity(t *testing.T) {
	_, dbTarget := seedWorkedCase3CanaryHousehold(t)
	asOf := "2026-06-15"

	for _, scope := range planning.AllViewScopes() {
		polBytes, err := json.Marshal(planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     scope,
		})
		if err != nil {
			t.Fatalf("Marshal preset %s: %v", scope, err)
		}
		polPath := writeTempVisibilityPolicyFile(t, "preset-"+string(scope)+".json", polBytes)

		for _, kind := range planning.AllPacketKinds() {
			formats := []planning.PacketFormat{planning.PacketFormatHTML, planning.PacketFormatJSON}
			if kind.SupportsSVG() {
				formats = append(formats, planning.PacketFormatSVG)
			}
			for _, format := range formats {
				t.Run(string(scope)+"/"+string(kind)+"/"+string(format), func(t *testing.T) {
					baseArgs := []string{
						"--db", dbTarget,
						"packet", string(kind),
						"--as-of", asOf,
						"--format", string(format),
					}
					if kind == planning.PacketKindCPA {
						baseArgs = append(baseArgs, "--tax-year", "2026")
					}
					scopeOut, err := runPacketArgs(append(append([]string{}, baseArgs...), "--scope", string(scope))...)
					if err != nil {
						t.Fatalf("runPacketArgs(--scope %s): %v", scope, err)
					}
					policyOut, err := runPacketArgs(append(append([]string{}, baseArgs...), "--visibility-policy", polPath)...)
					if err != nil {
						t.Fatalf("runPacketArgs(--visibility-policy %s): %v", scope, err)
					}
					if scopeOut != policyOut {
						t.Errorf("preset %s %s/%s output not bit-for-bit identical between --scope and --visibility-policy", scope, kind, format)
					}
				})
			}
		}
	}
}
