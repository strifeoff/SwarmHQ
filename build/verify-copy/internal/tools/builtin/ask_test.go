package builtin

// This file tests the ask_user tool: the question travels to the delivery
// function, the answer comes back as the tool result, and the refusals read
// clearly instead of failing silently.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// TestAskUserReturnsTheAnswer checks the round trip: the question reaches the
// asker and its answer becomes the result the model sees.
func TestAskUserReturnsTheAnswer(t *testing.T) {
	var asked string
	tool := NewAskUser(func(question string, _ []string) (string, error) {
		asked = question
		return "сделай в каталоге src", nil
	})
	if tool.Name() != "ask_user" {
		t.Errorf("Name() = %q", tool.Name())
	}
	got, err := tool.Run(context.Background(), json.RawMessage(`{"question":"куда класть код?"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got != "сделай в каталоге src" {
		t.Errorf("result = %q", got)
	}
	if asked != "куда класть код?" {
		t.Errorf("the asker got %q", asked)
	}
}

// TestAskUserCarriesOptions checks the ready answers: they reach the asker
// cleaned of blanks and duplicates, and a question without them passes none.
func TestAskUserCarriesOptions(t *testing.T) {
	var gotOptions []string
	tool := NewAskUser(func(_ string, options []string) (string, error) {
		gotOptions = options
		return "да", nil
	})
	_, err := tool.Run(context.Background(), json.RawMessage(`{"question":"какой стиль?","options":[" строгий ","строгий","  ","свободный"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(gotOptions) != 2 || gotOptions[0] != "строгий" || gotOptions[1] != "свободный" {
		t.Errorf("the asker got %q, want the cleaned unique options", gotOptions)
	}
	// An open question hands the asker no options at all.
	gotOptions = []string{"мусор"}
	if _, err := tool.Run(context.Background(), json.RawMessage(`{"question":"вопрос?"}`)); err != nil {
		t.Fatal(err)
	}
	if gotOptions != nil {
		t.Errorf("an open question passed %q, want none", gotOptions)
	}
	// Too many options are refused instead of flooding the dialog.
	many := `{"question":"?","options":["1","2","3","4","5","6","7"]}`
	if _, err := tool.Run(context.Background(), json.RawMessage(many)); err == nil {
		t.Error("seven options were accepted, want the limit refused")
	}
}

// TestAskUserRefusals checks the three refusals: no question, an unparsable
// argument, and a run without an asker.
func TestAskUserRefusals(t *testing.T) {
	tool := NewAskUser(func(string, []string) (string, error) { return "ok", nil })
	if _, err := tool.Run(context.Background(), json.RawMessage(`{"question":"   "}`)); err == nil {
		t.Error("an empty question was accepted")
	}
	if _, err := tool.Run(context.Background(), json.RawMessage(`{не json`)); err == nil {
		t.Error("unparsable arguments were accepted")
	}
	// A tool built without an asker stays in the catalog but cannot ask.
	quiet := NewAskUser(nil)
	_, err := quiet.Run(context.Background(), json.RawMessage(`{"question":"?"}`))
	if err == nil || !strings.Contains(err.Error(), "недоступны") {
		t.Errorf("without an asker: err = %v", err)
	}
}

// TestAskUserParameters checks the schema the model is given.
func TestAskUserParameters(t *testing.T) {
	params := NewAskUser(nil).Parameters()
	props, ok := params["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties = %T", params["properties"])
	}
	if _, ok := props["question"]; !ok {
		t.Error("the schema misses the question argument")
	}
	options, ok := props["options"].(map[string]any)
	if !ok {
		t.Fatal("the schema misses the options argument")
	}
	if options["type"] != "array" || options["maxItems"] != MaxAskOptions {
		t.Errorf("options schema = %v, want a bounded array", options)
	}
	required, ok := params["required"].([]string)
	if !ok || len(required) != 1 || required[0] != "question" {
		t.Errorf("required = %v", params["required"])
	}
}
