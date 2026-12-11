package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/luckfu/gemini-hands/internal/runtime"
)

func TestMain(m *testing.M) {
	if IsWorker(os.Args[1:]) {
		RunWorker()
		return
	}
	os.Exit(m.Run())
}

func decodeSnap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("unmarshal %q: %v", raw, err)
	}
	return out
}

func TestManagerCapturesPrintLogsAndClips(t *testing.T) {
	mgr := NewManager()
	t.Cleanup(func() { mgr.CloseAll() })
	rt := runtime.New(2000, t.TempDir())
	code := "print('hello', 1)\nprint('你好世界', 2)\nprint('" + strings.Repeat("中", 2500) + "')\nreturn 'ok'\n"
	raw, err := mgr.Start(rt, "s1", code, 5000, func(string, string, map[string]any) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	snap := decodeSnap(t, raw)
	if snap["status"] != "completed" || snap["result"] != "ok" {
		t.Fatalf("snap %#v", snap)
	}
	logs, _ := snap["logs"].([]any)
	if len(logs) != 3 {
		t.Fatalf("logs %#v", logs)
	}
	if logs[0] != "hello 1" || logs[1] != "你好世界 2" {
		t.Fatalf("unexpected logs %#v", logs[:2])
	}
	longLog, _ := logs[2].(string)
	if !utf8.ValidString(longLog) || utf8.RuneCountInString(longLog) != maxLogChars+1 {
		t.Fatalf("long log runes=%d valid=%v", utf8.RuneCountInString(longLog), utf8.ValidString(longLog))
	}
}

func TestManagerTimeoutKillsInfiniteLoop(t *testing.T) {
	mgr := NewManager()
	mgr.timeout = 300 * time.Millisecond
	t.Cleanup(func() { mgr.CloseAll() })
	rt := runtime.New(2000, t.TempDir())
	raw, err := mgr.Start(rt, "s1", "while True:\n    pass\n", 3000, func(string, string, map[string]any) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	snap := decodeSnap(t, raw)
	if snap["status"] != "failed" || snap["running"] != false {
		t.Fatalf("snap %#v", snap)
	}
	errMsg, _ := snap["error"].(string)
	if !strings.Contains(errMsg, "timed out") {
		t.Fatalf("expected timeout error, got %q", errMsg)
	}
}

func TestManagerCancelAndCloseAll(t *testing.T) {
	mgr := NewManager()
	t.Cleanup(func() { mgr.CloseAll() })
	rt := runtime.New(2000, t.TempDir())
	noop := func(string, string, map[string]any) (string, error) { return "", nil }

	raw1, err := mgr.Start(rt, "s1", "await sleep(30)\nreturn 1\n", 50, noop)
	if err != nil {
		t.Fatal(err)
	}
	snap1 := decodeSnap(t, raw1)
	if snap1["running"] != true {
		t.Fatalf("expected running, got %#v", snap1)
	}
	id1 := snap1["execution_id"].(string)
	canceledRaw, err := mgr.Cancel("s1", id1)
	if err != nil {
		t.Fatal(err)
	}
	canceled := decodeSnap(t, canceledRaw)
	if canceled["status"] != "cancelled" || canceled["running"] != false {
		t.Fatalf("cancel snap %#v", canceled)
	}

	raw2, err := mgr.Start(rt, "s1", "await sleep(30)\nreturn 2\n", 50, noop)
	if err != nil {
		t.Fatal(err)
	}
	snap2 := decodeSnap(t, raw2)
	if snap2["running"] != true {
		t.Fatalf("expected second script running, got %#v", snap2)
	}
	id2 := snap2["execution_id"].(string)
	if killed := mgr.CloseAll(); killed != 1 {
		t.Fatalf("CloseAll killed %d, want 1", killed)
	}
	polledRaw, err := mgr.Poll("s1", id2, 500)
	if err != nil {
		t.Fatal(err)
	}
	polled := decodeSnap(t, polledRaw)
	if polled["status"] != "cancelled" || polled["running"] != false {
		t.Fatalf("polled after CloseAll %#v", polled)
	}
}

func TestManagerTruncatesLargeResultAndLogs(t *testing.T) {
	mgr := NewManager()
	t.Cleanup(func() { mgr.CloseAll() })
	rt := runtime.New(2000, t.TempDir())
	noop := func(string, string, map[string]any) (string, error) { return "", nil }

	// 1. Oversized UTF-8 string result (~36 KB > 24 KB limit).
	bigStrCode := "return '" + strings.Repeat("中", 12000) + "'\n"
	rawStr, err := mgr.Start(rt, "s1", bigStrCode, 5000, noop)
	if err != nil {
		t.Fatal(err)
	}
	if len(rawStr) > maxResultBytes+4*1024 {
		t.Fatalf("oversized snapshot len=%d", len(rawStr))
	}
	snapStr := decodeSnap(t, rawStr)
	if snapStr["status"] != "completed" || snapStr["truncated"] != true {
		t.Fatalf("expected truncated=true, got %#v", snapStr)
	}
	note, _ := snapStr["truncation_note"].(string)
	if note == "" {
		t.Fatalf("missing truncation_note: %#v", snapStr)
	}
	preview, ok := snapStr["result"].(string)
	if !ok || !utf8.ValidString(preview) || len(preview) > maxResultBytes {
		t.Fatalf("invalid truncated result: ok=%v valid=%v len=%d", ok, utf8.ValidString(preview), len(preview))
	}

	// 2. Oversized non-string result (list > 30 KB JSON).
	bigListCode := "return ['" + strings.Repeat("x", 500) + "' for i in range(80)]\n"
	rawList, err := mgr.Start(rt, "s1", bigListCode, 5000, noop)
	if err != nil {
		t.Fatal(err)
	}
	snapList := decodeSnap(t, rawList)
	if snapList["status"] != "completed" || snapList["truncated"] != true {
		t.Fatalf("expected truncated list snapshot, got %#v", snapList)
	}

	// 3. Oversized logs (~25 KB printed > 8 KB log byte budget).
	bigLogsCode := "for i in range(50):\n    print('" + strings.Repeat("L", 500) + "')\nreturn 'done'\n"
	rawLogs, err := mgr.Start(rt, "s1", bigLogsCode, 5000, noop)
	if err != nil {
		t.Fatal(err)
	}
	snapLogs := decodeSnap(t, rawLogs)
	if snapLogs["status"] != "completed" || snapLogs["logs_truncated"] != true {
		t.Fatalf("expected logs_truncated=true, got %#v", snapLogs)
	}
	logs, _ := snapLogs["logs"].([]any)
	totalLogBytes := 0
	for _, entry := range logs {
		totalLogBytes += len(entry.(string))
	}
	if totalLogBytes > maxLogTotalBytes {
		t.Fatalf("log bytes=%d exceeded budget %d", totalLogBytes, maxLogTotalBytes)
	}
}

func TestManagerContextCancellation(t *testing.T) {
	mgr := NewManager()
	t.Cleanup(func() { mgr.CloseAll() })
	rt := runtime.New(2000, t.TempDir())
	noop := func(string, string, map[string]any) (string, error) { return "", nil }

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := mgr.StartContext(ctx, rt, "s1", "await sleep(30)\nreturn 1\n", 5000, noop)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("StartContext did not wake promptly on ctx cancellation")
	}
}

func TestManagerGatherConcurrent(t *testing.T) {
	mgr := NewManager()
	t.Cleanup(func() { mgr.CloseAll() })
	rt := runtime.New(2000, t.TempDir())

	var active atomic.Int32
	var peak atomic.Int32
	invoke := func(_ string, name string, args map[string]any) (string, error) {
		cur := active.Add(1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(80 * time.Millisecond)
		return name + ":" + args["Path"].(string), nil
	}

	code := `
res = await gather([
    tools.read_file({"Path": "/a"}),
    tools.read_file({"Path": "/b"}),
    tools.read_file({"Path": "/c"}),
    tools.read_file({"Path": "/d"}),
])
var_res = await gather(
    tools.list_dir({"Path": "/x"}),
    tools.list_dir({"Path": "/y"}),
)
async def local_add(a, b):
    return a + b
mixed = await gather([local_add(2, 3), tools.read_file({"Path": "/z"})])
return {
    "list": [r["text"] for r in res],
    "var": [r["text"] for r in var_res],
    "mixed": [mixed[0], mixed[1]["text"]],
}
`
	raw, err := mgr.Start(rt, "s1", code, 5000, invoke)
	if err != nil {
		t.Fatal(err)
	}
	snap := decodeSnap(t, raw)
	if snap["status"] != "completed" {
		t.Fatalf("gather failed: %#v", snap)
	}
	if peak.Load() < 2 {
		t.Fatalf("expected concurrent tool invocations, peak concurrency=%d", peak.Load())
	}
	resMap, _ := snap["result"].(map[string]any)
	gotList, _ := resMap["list"].([]any)
	wantList := []string{"read_file:/a", "read_file:/b", "read_file:/c", "read_file:/d"}
	if len(gotList) != len(wantList) {
		t.Fatalf("unexpected list result: %#v", gotList)
	}
	for i, want := range wantList {
		if gotList[i] != want {
			t.Fatalf("list[%d]=%v want %q", i, gotList[i], want)
		}
	}
	gotVar, _ := resMap["var"].([]any)
	if len(gotVar) != 2 || gotVar[0] != "list_dir:/x" || gotVar[1] != "list_dir:/y" {
		t.Fatalf("unexpected var result: %#v", gotVar)
	}
	gotMixed, _ := resMap["mixed"].([]any)
	if len(gotMixed) != 2 || gotMixed[0] != float64(5) || gotMixed[1] != "read_file:/z" {
		t.Fatalf("unexpected mixed result: %#v", gotMixed)
	}
}

func TestManagerSessionMemoryPersistsAcrossExecutions(t *testing.T) {
	mgr := NewManager()
	t.Cleanup(func() { mgr.CloseAll() })
	rt := runtime.New(2000, t.TempDir())
	noop := func(string, string, map[string]any) (string, error) { return "", nil }

	raw1, err := mgr.Start(rt, "s1", `
mem.set("scan", {"files": ["a.go", "b.go"], "count": 2})
mem.set("note", "keep me")
return {"keys": mem.keys(), "has_scan": mem.has("scan")}
`, 5000, noop)
	if err != nil {
		t.Fatal(err)
	}
	snap1 := decodeSnap(t, raw1)
	if snap1["status"] != "completed" {
		t.Fatalf("exec 1 failed: %#v", snap1)
	}

	// Second execution in same session sees cached state; different session does not.
	raw2, err := mgr.Start(rt, "s1", `
scan = mem.get("scan")
deleted = mem.delete("note")
return {"count": scan["count"], "files": scan["files"], "deleted": deleted, "keys": mem.keys()}
`, 5000, noop)
	if err != nil {
		t.Fatal(err)
	}
	snap2 := decodeSnap(t, raw2)
	if snap2["status"] != "completed" {
		t.Fatalf("exec 2 failed: %#v", snap2)
	}
	res2, _ := snap2["result"].(map[string]any)
	if res2["count"] != float64(2) || res2["deleted"] != true {
		t.Fatalf("unexpected exec 2 result: %#v", res2)
	}

	rawOther, err := mgr.Start(rt, "s2", `return {"scan": mem.get("scan", "missing"), "keys": mem.keys()}`, 5000, noop)
	if err != nil {
		t.Fatal(err)
	}
	snapOther := decodeSnap(t, rawOther)
	resOther, _ := snapOther["result"].(map[string]any)
	if resOther["scan"] != "missing" {
		t.Fatalf("session memory leaked across sessions: %#v", resOther)
	}
}

func TestManagerMemGetFidelityAndGatherEdgeCases(t *testing.T) {
	mgr := NewManager()
	t.Cleanup(func() { mgr.CloseAll() })
	rt := runtime.New(2000, t.TempDir())
	invoke := func(_ string, name string, args map[string]any) (string, error) {
		return name + ":" + args["Path"].(string), nil
	}

	raw1, err := mgr.Start(rt, "s1", `
mem.set("num_float", 1.0)
mem.set("num_int", 1)
mem.set("big_int", 9007199254740993)
mem.set("ordered", {"z": 1, "a": 2, "m": 3})
return True
`, 5000, invoke)
	if err != nil {
		t.Fatal(err)
	}
	if snap := decodeSnap(t, raw1); snap["status"] != "completed" {
		t.Fatalf("exec 1 failed: %#v", snap)
	}

	raw2, err := mgr.Start(rt, "s1", `
nf = mem.get("num_float")
ni = mem.get("num_int")
bi = mem.get("big_int")
od = mem.get("ordered")
async def boom():
    raise ValueError("bad")
gathered = await gather([boom(), tools.read_file({"Path": "/ok"})], return_exceptions=True)
gen_res = await gather((tools.read_file({"Path": p}) for p in ["/x", "/y"]))
return {
    "float_ok": isinstance(nf, float) and (not isinstance(nf, int)),
    "int_ok": isinstance(ni, int) and (not isinstance(ni, float)),
    "bigint_ok": (bi == 9007199254740993) and (str(bi) == "9007199254740993"),
    "keys": list(od.keys()),
    "exc_ok": isinstance(gathered[0], Exception) and isinstance(gathered[0], ValueError) and str(gathered[0]) == "bad",
    "ok_text": gathered[1]["text"],
    "gen_texts": [r["text"] for r in gen_res],
}
`, 5000, invoke)
	if err != nil {
		t.Fatal(err)
	}
	snap2 := decodeSnap(t, raw2)
	if snap2["status"] != "completed" {
		t.Fatalf("exec 2 failed: %#v", snap2)
	}
	res, _ := snap2["result"].(map[string]any)
	if res["float_ok"] != true || res["int_ok"] != true || res["bigint_ok"] != true || res["exc_ok"] != true || res["ok_text"] != "read_file:/ok" {
		t.Fatalf("unexpected fidelity/gather result: %#v", res)
	}
	keys, _ := res["keys"].([]any)
	if len(keys) != 3 || keys[0] != "z" || keys[1] != "a" || keys[2] != "m" {
		t.Fatalf("dict key order lost: %#v", keys)
	}
	genTexts, _ := res["gen_texts"].([]any)
	if len(genTexts) != 2 || genTexts[0] != "read_file:/x" || genTexts[1] != "read_file:/y" {
		t.Fatalf("unexpected generator gather result: %#v", genTexts)
	}

	if _, err := Exec(`await gather([], max_concurrency=True)`, nil); err == nil {
		t.Fatalf("expected error for boolean max_concurrency")
	} else if pe, ok := err.(*pyExc); !ok || pe.typ != "TypeError" {
		t.Fatalf("expected TypeError for boolean max_concurrency, got %#v (%v)", err, err)
	}
	if _, err := Exec(`await gather((1 // 0 for _ in [1]))`, nil); err == nil {
		t.Fatalf("expected error from generator")
	} else if pe, ok := err.(*pyExc); !ok || pe.typ != "ZeroDivisionError" {
		t.Fatalf("expected ZeroDivisionError from generator, got %#v (%v)", err, err)
	}
}
