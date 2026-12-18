package deploy

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestMaterializeRejectsCompositeFlagConflict(t *testing.T) {
	const specJSON = `{"method":"mtp","num_speculative_tokens":3}`
	const kvJSON = `{"kv_connector":"LMCacheConnectorV1","kv_role":"kv_both"}`

	cases := []struct {
		name           string
		input          MaterializeInput
		wantKey        string
		wantFlag       string
		wantFieldValue string
		wantExtraValue string
	}{
		{
			name: "speculative algorithm and tokens conflict with --speculative-config",
			input: MaterializeInput{
				Engine:    EngineVLLM,
				Raw:       map[string]any{"speculative_algorithm": "mtp", "speculative_tokens": 5},
				ExtraArgs: []string{"--speculative-config", specJSON},
			},
			wantKey:        "speculative_algorithm",
			wantFlag:       "--speculative-config",
			wantFieldValue: "mtp",
			wantExtraValue: specJSON,
		},
		{
			name: "matching speculative values still conflict to keep one source of truth",
			input: MaterializeInput{
				Engine:    EngineVLLM,
				Raw:       map[string]any{"speculative_algorithm": "mtp", "speculative_tokens": 3},
				ExtraArgs: []string{"--speculative-config", specJSON},
			},
			wantKey:        "speculative_algorithm",
			wantFlag:       "--speculative-config",
			wantFieldValue: "mtp",
			wantExtraValue: specJSON,
		},
		{
			name: "speculative tokens alone conflicts with --speculative-config",
			input: MaterializeInput{
				Engine:    EngineVLLM,
				Raw:       map[string]any{"speculative_tokens": 5},
				ExtraArgs: []string{"--speculative-config", specJSON},
			},
			wantKey:        "speculative_tokens",
			wantFlag:       "--speculative-config",
			wantFieldValue: "5",
			wantExtraValue: specJSON,
		},
		{
			name: "speculative draft model conflicts with inline --speculative-config=",
			input: MaterializeInput{
				Engine:    EngineVLLM,
				Raw:       map[string]any{"speculative_draft_model": "/models/draft"},
				ExtraArgs: []string{"--speculative-config=" + specJSON},
			},
			wantKey:        "speculative_draft_model",
			wantFlag:       "--speculative-config",
			wantFieldValue: "/models/draft",
			wantExtraValue: specJSON,
		},
		{
			name: "underscore --speculative_config conflicts with quick_params",
			input: MaterializeInput{
				Engine:    EngineVLLM,
				Raw:       map[string]any{"speculative_algorithm": "eagle3"},
				ExtraArgs: []string{"--speculative_config", specJSON},
			},
			wantKey:        "speculative_algorithm",
			wantFlag:       "--speculative-config",
			wantFieldValue: "eagle3",
			wantExtraValue: specJSON,
		},
		{
			name: "kv disk offload conflicts with opaque --kv-transfer-config",
			input: MaterializeInput{
				Engine:    EngineVLLM,
				Raw:       map[string]any{"kv_offloading_size": 8, "kv_disk_offload": true, "shared_kv_dir": "/mnt/kv"},
				ExtraArgs: []string{"--kv-transfer-config", kvJSON},
			},
			wantKey:        "kv_disk_offload",
			wantFlag:       "--kv-transfer-config",
			wantFieldValue: "true",
			wantExtraValue: kvJSON,
		},
		{
			name: "edit adding --speculative-config conflicts with restated Base speculative_algorithm",
			input: MaterializeInput{
				Engine:    EngineVLLM,
				Base:      &LaunchConfig{SpeculativeAlgorithm: "mtp", SpeculativeTokens: 3},
				Raw:       map[string]any{"speculative_algorithm": "mtp", "speculative_tokens": 3},
				ExtraArgs: []string{"--speculative-config", `{"method":"mtp","num_speculative_tokens":5}`},
			},
			wantKey:        "speculative_algorithm",
			wantFlag:       "--speculative-config",
			wantFieldValue: "mtp",
			wantExtraValue: `{"method":"mtp","num_speculative_tokens":5}`,
		},
		{
			name: "partial API edit adding --speculative-config conflicts with stored Base",
			input: MaterializeInput{
				Engine:    EngineVLLM,
				Base:      &LaunchConfig{SpeculativeTokens: 3},
				ExtraArgs: []string{"--speculative-config", specJSON},
			},
			wantKey:        "speculative_tokens",
			wantFlag:       "--speculative-config",
			wantFieldValue: "3",
			wantExtraValue: specJSON,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Materialize(tc.input)
			var product *messages.ProductError
			if !errors.As(err, &product) {
				t.Fatalf("error = %v, want ProductError %s", err, ErrorLaunchConfigConflict)
			}
			if product.Code() != ErrorLaunchConfigConflict {
				t.Fatalf("code = %q, want %q", product.Code(), ErrorLaunchConfigConflict)
			}
			params := product.Params()
			if params["key"] != tc.wantKey || params["flag"] != tc.wantFlag || fmt.Sprint(params["field_value"]) != tc.wantFieldValue || fmt.Sprint(params["extra_value"]) != tc.wantExtraValue {
				t.Fatalf("params = %#v, want key=%q flag=%q field_value=%q extra_value=%q",
					params, tc.wantKey, tc.wantFlag, tc.wantFieldValue, tc.wantExtraValue)
			}
		})
	}
}

func TestMaterializeCompositeFlagNonConflictsAndLegacySafety(t *testing.T) {
	const specJSON = `{"method":"mtp","num_speculative_tokens":3}`
	const kvJSON = `{"kv_connector":"LMCacheConnectorV1","kv_role":"kv_both"}`

	// Unrelated quick_params with --speculative-config succeed.
	out, err := Materialize(MaterializeInput{
		Engine:    EngineVLLM,
		Base:      &LaunchConfig{MaxModelLen: 8192},
		Raw:       map[string]any{"max_model_len": 4096},
		ExtraArgs: []string{"--speculative-config", specJSON},
	})
	if err != nil {
		t.Fatalf("unrelated edit with --speculative-config failed: %v", err)
	}
	if out.Quick.MaxModelLen != 4096 {
		t.Fatalf("max_model_len = %d, want 4096", out.Quick.MaxModelLen)
	}

	// kv_offloading_size uses --kv-offloading-size (not --kv-transfer-config), so no conflict.
	if _, err := Materialize(MaterializeInput{
		Engine:    EngineVLLM,
		Raw:       map[string]any{"kv_offloading_size": 8},
		ExtraArgs: []string{"--kv-transfer-config", kvJSON},
	}); err != nil {
		t.Fatalf("kv_offloading_size with custom --kv-transfer-config failed: %v", err)
	}

	// Legacy re-materialization of a pre-existing stored row must never error.
	if _, err := materialize(MaterializeInput{
		Engine:    EngineVLLM,
		Raw:       map[string]any{"speculative_algorithm": "mtp", "speculative_tokens": 5},
		ExtraArgs: []string{"--speculative-config", specJSON},
	}, true); err != nil {
		t.Fatalf("legacy materialize must not refuse pre-existing rows: %v", err)
	}
}

func TestMaterializeReportsCompositeFlagParams(t *testing.T) {
	const userSpec = `{"method":"mtp","num_speculative_tokens":3}`
	const templateSpec = `{"method":"dspark","num_speculative_tokens":7}`

	wantFor := func(flag, value, source string, keys ...string) []CompositeFlagParam {
		out := make([]CompositeFlagParam, 0, len(keys))
		for _, key := range keys {
			out = append(out, CompositeFlagParam{Key: key, Flag: flag, Value: value, Source: source})
		}
		return out
	}

	t.Run("extra_args speculative-config", func(t *testing.T) {
		out, err := Materialize(MaterializeInput{
			Engine:    EngineVLLM,
			ExtraArgs: []string{"--block-size", "1024", "--speculative-config", userSpec},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := wantFor("--speculative-config", userSpec, "extra_args",
			"speculative_algorithm", "speculative_draft_model", "speculative_tokens")
		if !reflect.DeepEqual(out.CompositeFlagParams, want) {
			t.Fatalf("CompositeFlagParams = %#v, want %#v", out.CompositeFlagParams, want)
		}
	})

	t.Run("template_args speculative-config", func(t *testing.T) {
		out, err := Materialize(MaterializeInput{
			Engine:       EngineVLLM,
			TemplateArgs: []string{"--speculative-config", templateSpec},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := wantFor("--speculative-config", templateSpec, "template_args",
			"speculative_algorithm", "speculative_draft_model", "speculative_tokens")
		if !reflect.DeepEqual(out.CompositeFlagParams, want) {
			t.Fatalf("CompositeFlagParams = %#v, want %#v", out.CompositeFlagParams, want)
		}
	})

	t.Run("extra_args shadows template_args for same composite flag", func(t *testing.T) {
		out, err := Materialize(MaterializeInput{
			Engine:       EngineVLLM,
			TemplateArgs: []string{"--speculative-config", templateSpec},
			ExtraArgs:    []string{"--speculative-config=" + userSpec},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := wantFor("--speculative-config", userSpec, "extra_args",
			"speculative_algorithm", "speculative_draft_model", "speculative_tokens")
		if !reflect.DeepEqual(out.CompositeFlagParams, want) {
			t.Fatalf("CompositeFlagParams = %#v, want %#v", out.CompositeFlagParams, want)
		}
	})

	t.Run("no composite flags yields nil", func(t *testing.T) {
		out, err := Materialize(MaterializeInput{
			Engine:    EngineVLLM,
			ExtraArgs: []string{"--max-model-len", "8192", "--block-size", "1024"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.CompositeFlagParams) != 0 {
			t.Fatalf("CompositeFlagParams = %#v, want empty", out.CompositeFlagParams)
		}
	})

	t.Run("sglang single-key speculative flags yield nil", func(t *testing.T) {
		out, err := Materialize(MaterializeInput{
			Engine:    EngineSGLang,
			ExtraArgs: []string{"--speculative-algorithm", "EAGLE3"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.CompositeFlagParams) != 0 {
			t.Fatalf("CompositeFlagParams = %#v, want empty", out.CompositeFlagParams)
		}
	})

	t.Run("underscore spelling canonicalizes flag in CompositeFlagParams and SharedFlagParamKeys", func(t *testing.T) {
		args := []string{"--speculative_config", userSpec}
		keys, err := SharedFlagParamKeys(EngineVLLM, args)
		if err != nil {
			t.Fatal(err)
		}
		wantKeys := []string{"speculative_algorithm", "speculative_draft_model", "speculative_tokens"}
		if !reflect.DeepEqual(keys, wantKeys) {
			t.Fatalf("SharedFlagParamKeys = %v, want %v", keys, wantKeys)
		}
		got, err := CompositeFlagParams(EngineVLLM, nil, args)
		if err != nil {
			t.Fatal(err)
		}
		want := wantFor("--speculative-config", userSpec, "extra_args", wantKeys...)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("CompositeFlagParams = %#v, want %#v", got, want)
		}
	})
}
