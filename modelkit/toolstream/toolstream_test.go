package toolstream

import (
	"strings"
	"testing"
)

func TestAppendOrStartOpenAIShape(t *testing.T) {
	acc := New[int]()
	// Identity only on the first delta, arguments split mid-string.
	if err := acc.AppendOrStart(0, "call_1", "edit", `{"path":"a.go","old":"he`); err != nil {
		t.Fatal(err)
	}
	if err := acc.AppendOrStart(0, "", "", `llo"}`); err != nil {
		t.Fatal(err)
	}
	if err := acc.AppendOrStart(1, "call_2", "read", `{"path":"b.go"}`); err != nil {
		t.Fatal(err)
	}
	calls, errs := acc.FinishAll()
	if len(errs) != 0 || len(calls) != 2 {
		t.Fatalf("calls=%v errs=%v", calls, errs)
	}
	if calls[0].ID != "call_1" || !strings.Contains(calls[0].Arguments, `"hello"`) {
		t.Fatalf("call0=%+v", calls[0])
	}
	if calls[1].Name != "read" {
		t.Fatalf("call1=%+v", calls[1])
	}
}

func TestFinishFinalInputWins(t *testing.T) {
	acc := New[string]()
	acc.Start("item_1", "call_9", "edit", `{"a":`)
	final := `{"a":1}`
	call, ok, err := acc.Finish("item_1", &final)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if call.Arguments != final {
		t.Fatalf("got %s", call.Arguments)
	}
}

func TestFinishRepairsTruncatedArgs(t *testing.T) {
	acc := New[int]()
	acc.Start(0, "c1", "edit", "")
	acc.Append(0, `{"path":"x","new":"abc`)
	call, ok, err := acc.Finish(0, nil)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if !strings.Contains(call.Arguments, `"abc"`) {
		t.Fatalf("got %s", call.Arguments)
	}
}

func TestFinishUnparseableIsExplicitError(t *testing.T) {
	acc := New[int]()
	acc.Start(0, "c1", "edit", "not json at all {{{")
	_, ok, err := acc.Finish(0, nil)
	if !ok || err == nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	ie, isIE := err.(*InputError)
	if !isIE || ie.Raw != "not json at all {{{" {
		t.Fatalf("err=%#v", err)
	}
}

func TestFinishMissingKeyNoop(t *testing.T) {
	acc := New[int]()
	_, ok, err := acc.Finish(7, nil)
	if ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestPartialInputPreview(t *testing.T) {
	acc := New[int]()
	acc.Start(0, "c1", "edit", `{"path":"x","n":12`)
	v := acc.PartialInput(0)
	m, ok := v.(map[string]any)
	if !ok || m["path"] != "x" {
		t.Fatalf("got %#v", v)
	}
}
