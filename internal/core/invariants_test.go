package core

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestWorkloadKindScopeExcludesStubEnums(t *testing.T) {
	want := []WorkloadKind{WorkloadVideo, WorkloadLLM, WorkloadGeneral}
	if !slices.Equal(AllWorkloadKinds, want) {
		t.Fatalf("AllWorkloadKinds = %v, want %v", AllWorkloadKinds, want)
	}
	for _, retired := range []string{"image", "audio", "music", "schedule", ""} {
		if _, ok := ParseWorkloadKind(retired); ok {
			t.Errorf("ParseWorkloadKind(%q) unexpectedly succeeded; retired stub kinds must be rejected", retired)
		}
	}
}

func TestHistoryAddRecordStripsAllInFlightFields(t *testing.T) {
	store := LoadHistoryStore(filepath.Join(t.TempDir(), "history.json"))
	now := time.Now().UTC().Truncate(time.Second)
	ended := now
	rec := HistoryRecord{
		ID:          "sess-strip-check",
		Kind:        HistoryKindSession,
		InFlight:    true,
		AccountID:   "acc-1",
		AccountName: "tester",
		SessionName: "s1",
		Endpoint:    "gpu-l4-test",
		StartedAt:   now.Add(-5 * time.Minute),
		EndedAt:     &ended,
		DurationSec: 300,
	}

	// Non-zero every in-flight crash-recovery field listed after StartBalance in HistoryRecord.
	rv := reflect.ValueOf(&rec).Elem()
	rt := rv.Type()
	inFlightSection := false
	var checked []string
	for i := range rt.NumField() {
		f := rt.Field(i)
		if f.Name == "StartBalance" {
			inFlightSection = true
		}
		if !inFlightSection {
			continue
		}
		checked = append(checked, f.Name)
		fv := rv.Field(i)
		switch fv.Kind() {
		case reflect.String:
			fv.SetString("non-empty")
		case reflect.Bool:
			fv.SetBool(true)
		case reflect.Int:
			fv.SetInt(42)
		case reflect.Float64:
			fv.SetFloat(3.14)
		case reflect.Ptr:
			switch fv.Type() {
			case reflect.TypeFor[*time.Time]():
				ts := now
				fv.Set(reflect.ValueOf(&ts))
			case reflect.TypeFor[*float64]():
				v := 1.25
				fv.Set(reflect.ValueOf(&v))
			case reflect.TypeFor[*int]():
				v := 42
				fv.Set(reflect.ValueOf(&v))
			case reflect.TypeFor[*string]():
				v := "non-empty"
				fv.Set(reflect.ValueOf(&v))
			case reflect.TypeFor[*bool]():
				v := true
				fv.Set(reflect.ValueOf(&v))
			default:
				t.Fatalf("unsupported pointer field %s (%s) in HistoryRecord in-flight section", f.Name, fv.Type())
			}
		default:
			t.Fatalf("unsupported kind %s for HistoryRecord.%s", fv.Kind(), f.Name)
		}
	}
	if len(checked) < 20 {
		t.Fatalf("expected >=20 in-flight fields, found %d", len(checked))
	}

	if err := store.AddRecord(rec); err != nil {
		t.Fatalf("AddRecord: %v", err)
	}
	got, _ := store.Query(HistoryFilter{Kind: HistoryKindSession}, now)
	if len(got) != 1 {
		t.Fatalf("expected 1 stored record, got %d", len(got))
	}
	if got[0].InFlight {
		t.Fatalf("closed record still has InFlight=true")
	}
	gv := reflect.ValueOf(got[0])
	for _, name := range checked {
		if !gv.FieldByName(name).IsZero() {
			t.Errorf("AddRecord leaked non-zero in-flight field %s = %v", name, gv.FieldByName(name).Interface())
		}
	}
}

func TestClassifyProvisionFailureUnknownNeverSafeRetry(t *testing.T) {
	definiteNonAlloc := map[ProvisionOutcomeKind]bool{
		OutcomeCapacity503:        true,
		OutcomeUnsupportedTier400: true,
		OutcomeRateLimited:        true,
		OutcomeAuthError:          true,
		OutcomePrecondition412:    true,
		OutcomePreSubmitError:     true,
		OutcomeAllocated:          true,
	}
	cases := []struct {
		name     string
		exitCode int
		timedOut bool
		stderr   string
	}{
		{"timed_out", 1, true, ""},
		{"read_timeout", 1, false, "requests.exceptions.ReadTimeout: read timed out"},
		{"http_502", 1, false, "HTTPError: 502 Bad Gateway"},
		{"http_504", 1, false, "HTTPError: 504 Gateway Timeout"},
		{"http_520_unknown", 1, false, "HTTPError: 520 Web Server Returned an Unknown Error"},
		{"eof_disconnect", 1, false, "RemoteDisconnected: remote end closed connection"},
		{"generic_post_assign_crash", 2, false, "PermissionError: cannot write sessions.json"},
		{"empty_error", 1, false, ""},
	}
	for _, tc := range cases {
		out := ClassifyProvisionFailure(tc.exitCode, tc.timedOut, "", tc.stderr, "A100 高配")
		if definiteNonAlloc[out.Kind] {
			t.Errorf("%s: got definite outcome %q, must not be classified as safe-to-clear/retry", tc.name, out.Kind)
		}
	}
}

// TestLoadAppSettingsPreservesDefaultsForOmittedKeys ensures legacy config files that omit
// newly introduced optional keys do not silently leave critical numeric/enum settings at invalid zero values.
func TestLoadAppSettingsPreservesDefaultsForOmittedKeys(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	minimalLegacy := `{"schemaVersion":2,"accounts":[{"id":"legacy-1","displayName":"Legacy","email":"u@example.com","tier":"colab_pro","authMode":"system_default_oauth2","sessionName":"s1"}]}`
	if err := os.WriteFile(cfgPath, []byte(minimalLegacy), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := LoadAppSettings(cfgPath)
	if len(loaded.Accounts) != 1 {
		t.Fatalf("expected 1 account, got %d", len(loaded.Accounts))
	}
	acc := loaded.Accounts[0]
	if acc.WorkloadKind == "" {
		t.Errorf("omitted workloadKind stayed empty")
	}
	if acc.RemoteServicePort < 1024 || acc.RemoteServicePort > 65535 {
		t.Errorf("omitted remoteServicePort invalid: %d", acc.RemoteServicePort)
	}
	if acc.IdleTimeoutMinutes < 5 {
		t.Errorf("omitted idleTimeoutMinutes invalid: %d", acc.IdleTimeoutMinutes)
	}
	if loaded.BackgroundRefreshSeconds < 60 {
		t.Errorf("omitted backgroundRefreshSeconds invalid: %d", loaded.BackgroundRefreshSeconds)
	}
}
