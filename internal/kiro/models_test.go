package kiro

import "testing"

func TestParseModelCatalog(t *testing.T) {
	models, def, ok := parseModelCatalog([]byte(`{"models":[
		{"model_id":"grok-4.7","model_name":"grok-4.7","context_window_tokens":500000},
		{"model_id":"deepseek-3.2","model_name":"DeepSeek 3.2","context_window_tokens":164000}
	],"default_model":"grok-4.7"}`))
	if !ok || len(models) != 2 || models[0].ID != "grok-4.7" || models[0].ContextWindow != 500000 || def != "grok-4.7" {
		t.Fatalf("parse = %+v default=%q ok=%v", models, def, ok)
	}
	if _, _, ok := parseModelCatalog([]byte(`{"models":[]}`)); ok {
		t.Error("empty model list should be rejected")
	}
}

func TestParseACPModelOptions(t *testing.T) {
	models, def, ok := parseACPModelOptions([]byte(`{"configOptions":[
		{"type":"select","id":"model","currentValue":"grok-4.7","options":[
			{"value":"grok-4.7","name":"grok-4.7","description":"xAI Grok 4.7","_meta":{"kiro":{"hasEffort":true,"effortLevels":["low","medium","high","xhigh"],"defaultEffortLevel":"high","isDefaultModel":true}}},
			{"value":"deepseek-3.2","name":"deepseek-3.2","description":"DeepSeek 3.2","_meta":{"kiro":{"hasEffort":false}}}
		]},
		{"type":"select","id":"effortLevel","currentValue":"high","options":[{"value":"low","name":"Low"}]}
	]}`))
	if !ok || def != "grok-4.7" || len(models) != 2 {
		t.Fatalf("parse = %+v default=%q ok=%v", models, def, ok)
	}
	if len(models[0].EffortLevels) != 4 || models[0].EffortLevels[0] != "low" || models[0].DefaultEffort != "high" {
		t.Errorf("grok effort metadata = %+v", models[0])
	}
	if len(models[1].EffortLevels) != 0 || models[1].DefaultEffort != "" {
		t.Errorf("deepseek should have no effort levels: %+v", models[1])
	}
	if _, _, ok := parseACPModelOptions([]byte(`{"configOptions":[]}`)); ok {
		t.Error("empty configOptions should be rejected")
	}
}
