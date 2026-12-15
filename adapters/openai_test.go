package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAIAnswersAndRefusesEmpty(t *testing.T) {
	var got map[string]any
	answer := "A monsoon is a seasonal wind."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}, "finish_reason": "stop"}}})
	}))
	defer srv.Close()
	a, err := New(Config{Type: "openai", URL: srv.URL, Model: "gemma"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := a.Run(context.Background(), "text.generate", json.RawMessage(`{"prompt":"What is a monsoon?"}`))
	if err != nil || out.Text != answer {
		t.Fatalf("answer: %+v %v", out, err)
	}
	if kw, _ := got["chat_template_kwargs"].(map[string]any); kw["enable_thinking"] != false {
		t.Fatalf("thinking not turned off: %v", got)
	}
	answer = ""
	if _, err := a.Run(context.Background(), "text.generate", json.RawMessage(`{"prompt":"x"}`)); err == nil {
		t.Fatal("an empty answer passed as a result")
	}
}
