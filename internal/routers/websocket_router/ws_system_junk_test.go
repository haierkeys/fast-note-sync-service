package websocket_router

import (
	"encoding/json"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
)

func boolPtr(b bool) *bool { return &b }

// TestSystemJunkRejected_SwitchGatesEverything verifies the feature is inert unless the
// operator opts in: nil config, nil switch and explicit false all keep the pre-existing
// behavior, while only an explicit true rejects junk paths.
// TestSystemJunkRejected_SwitchGatesEverything 验证未显式开启时功能完全不动：nil 配置、
// nil 开关与显式 false 都保持原有行为，只有显式 true 才拒收垃圾路径。
func TestSystemJunkRejected_SwitchGatesEverything(t *testing.T) {
	if systemJunkRejected(nil, ".DS_Store") {
		t.Fatal("nil config must not reject anything")
	}

	off := &app.AppConfig{}
	off.App.SyncExcludeSystemJunk = nil
	if systemJunkRejected(off, ".DS_Store") {
		t.Fatal("unset switch must not reject (default false)")
	}

	off.App.SyncExcludeSystemJunk = boolPtr(false)
	if systemJunkRejected(off, ".DS_Store") {
		t.Fatal("explicit false must not reject")
	}

	on := &app.AppConfig{}
	on.App.SyncExcludeSystemJunk = boolPtr(true)
	for _, p := range []string{".DS_Store", "a/b/Thumbs.db", "x/desktop.ini", "._a.md"} {
		if !systemJunkRejected(on, p) {
			t.Errorf("switch on: expected reject for %q", p)
		}
	}
	// Not junk: normal hidden files and names merely containing "._".
	// 非垃圾文件：正常隐藏文件与只是含有 "._" 的文件名。
	for _, p := range []string{".gitignore", ".obsidian/app.json", "my._notes.md", "notes.md", ""} {
		if systemJunkRejected(on, p) {
			t.Errorf("switch on: expected allow for %q", p)
		}
	}
}

// TestRejectsSystemJunk_NilHandlerAndApp verifies the handler-level guard never panics on a
// handler built without an App container (as in unit tests).
// TestRejectsSystemJunk_NilHandlerAndApp 验证处理器层守卫在没有 App 容器时不会 panic。
func TestRejectsSystemJunk_NilHandlerAndApp(t *testing.T) {
	var nilHandler *WSHandler
	if nilHandler.rejectsSystemJunk(".DS_Store") {
		t.Fatal("nil handler must not reject")
	}
	if (&WSHandler{}).rejectsSystemJunk(".DS_Store") {
		t.Fatal("nil App must not reject")
	}
}

// TestSystemJunkResponse_PlainJSONCarriesPath pins the wire shape of the rejection: code 444
// (>= 300, the range plugins treat as an error) with data.path echoed as a string, which is
// the shape the upstream plugin's generic error branch reads to release a
// concurrency slot. The client behaviour itself is not exercised here. The response is sent
// without an action so it is JSON for both JSON and Protobuf clients.
// TestSystemJunkResponse_PlainJSONCarriesPath 固定拒收响应的线上形状：code 444（>= 300，
// 插件视为错误的范围）且 data.path 以字符串回显，这是上游插件通用错误分支读取并用于
// 释放并发名额的形状。客户端行为本身不在此测试范围内。该响应不带 action，JSON 与
// Protobuf 客户端收到的都是 JSON。
func TestSystemJunkResponse_PlainJSONCarriesPath(t *testing.T) {
	raw := code.ErrorInvalidPath.
		WithDetails("system junk file is not synced").
		WithData(map[string]string{"path": "a/b/.DS_Store"})

	// Mirror ToResponse's plain-JSON (no action) branch.
	// 与 ToResponse 的纯 JSON（不带 action）分支保持一致。
	content := pkgapp.Res{
		Code:    raw.Code(),
		Status:  raw.Status(),
		Message: raw.MsgIn("zh_cn"),
		Data:    raw.Data(),
	}
	if raw.HaveDetails() {
		content.Details = raw.Details()[0]
	}

	b, err := json.Marshal(content)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var parsed struct {
		Code    int            `json:"code"`
		Details string         `json:"details"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if parsed.Code != 444 {
		t.Fatalf("expected existing invalid-path code 444, got %d", parsed.Code)
	}
	if parsed.Code < 300 {
		t.Fatal("legacy clients only treat code >= 300 as an error carrying path")
	}
	path, ok := parsed.Data["path"].(string)
	if !ok || path != "a/b/.DS_Store" {
		t.Fatalf("expected data.path to echo the raw path as a string, got %v", parsed.Data["path"])
	}
	if parsed.Details == "" {
		t.Fatal("expected a human-readable details string")
	}
}

// TestBothSidesAction_DirectionDispatch covers the "both sides hold the entry, content
// differs" decision that the note, file and setting sync loops make. The direction is
// the caller's existing mtime comparison; bothSidesAction then decides only the
// client-newer outcome. The key regression: a server-newer junk entry must still be
// delivered (download side untouched), while a client-newer junk entry is skipped
// instead of being asked for.
// TestBothSidesAction_DirectionDispatch 覆盖笔记、附件、配置三个同步循环都会遇到的「双端
// 都有该条目但内容不同」判定。方向由调用方既有的 mtime 比较决定，bothSidesAction 只决定
// 「客户端更新」时的结果。关键回归点：服务端更新的垃圾条目仍必须下发（下载方向不受影响），
// 而客户端更新的垃圾条目应跳过而不是索要上传。
func TestBothSidesAction_DirectionDispatch(t *testing.T) {
	cfgWith := func(on *bool) *app.AppConfig {
		cfg := &app.AppConfig{}
		cfg.App.SyncExcludeSystemJunk = on
		return cfg
	}

	cases := []struct {
		name        string
		cfg         *app.AppConfig
		path        string
		clientNewer bool
		want        syncBothSidesAction
	}{
		// Server copy newer: always deliver, the switch must never suppress a download.
		// 服务端版本更新：始终下发，开关绝不能压制下载。
		{"server newer, switch on, junk -> deliver", cfgWith(boolPtr(true)), "a/.DS_Store", false, syncBothSidesDeliver},
		{"server newer, switch on, nested junk -> deliver", cfgWith(boolPtr(true)), "x/y/desktop.ini", false, syncBothSidesDeliver},
		{"server newer, switch on, AppleDouble -> deliver", cfgWith(boolPtr(true)), "att/._img.png", false, syncBothSidesDeliver},
		{"server newer, switch on, normal -> deliver", cfgWith(boolPtr(true)), "a/notes.md", false, syncBothSidesDeliver},
		{"server newer, switch off, junk -> deliver", cfgWith(boolPtr(false)), "a/.DS_Store", false, syncBothSidesDeliver},
		{"server newer, nil config, junk -> deliver", nil, "a/.DS_Store", false, syncBothSidesDeliver},

		// Client copy newer: the upload side. Junk is skipped only while the switch is on.
		// 客户端版本更新：上传方向。仅在开关开启时跳过垃圾条目。
		{"client newer, switch on, junk -> skip", cfgWith(boolPtr(true)), "a/.DS_Store", true, syncBothSidesSkip},
		{"client newer, switch on, nested junk -> skip", cfgWith(boolPtr(true)), "x/y/desktop.ini", true, syncBothSidesSkip},
		{"client newer, switch on, Thumbs.db -> skip", cfgWith(boolPtr(true)), "att/THUMBS.DB", true, syncBothSidesSkip},
		{"client newer, switch on, AppleDouble -> skip", cfgWith(boolPtr(true)), "att/._img.png", true, syncBothSidesSkip},
		{"client newer, switch off, junk -> request upload (unchanged)", cfgWith(boolPtr(false)), "a/.DS_Store", true, syncBothSidesRequestUpload},
		{"client newer, switch unset, junk -> request upload (unchanged)", cfgWith(nil), "a/Thumbs.db", true, syncBothSidesRequestUpload},
		{"client newer, nil config, junk -> request upload (unchanged)", nil, "a/.DS_Store", true, syncBothSidesRequestUpload},
		{"client newer, switch on, normal -> request upload", cfgWith(boolPtr(true)), "a/notes.md", true, syncBothSidesRequestUpload},
		{"client newer, switch on, hidden config -> request upload", cfgWith(boolPtr(true)), ".obsidian/app.json", true, syncBothSidesRequestUpload},
		{"client newer, switch on, junk only as directory -> request upload", cfgWith(boolPtr(true)), "Thumbs.db/notes.md", true, syncBothSidesRequestUpload},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := bothSidesAction(tc.cfg, tc.path, tc.clientNewer); got != tc.want {
				t.Fatalf("path %q clientNewer=%v: want %v, got %v", tc.path, tc.clientNewer, tc.want, got)
			}
		})
	}
}

// TestRequestUploadBothSides_MatchesDispatch pins the handler method the production
// loops call to the dispatch decision above, so the tested decision and the code
// path are the same function. A handler without an App keeps the pre-existing
// behaviour (always request).
// TestRequestUploadBothSides_MatchesDispatch 把生产循环调用的处理器方法与上面的分派决策钉在
// 一起，保证被测决策与实际代码路径是同一个函数。没有 App 的处理器保持原有行为（始终索要）。
func TestRequestUploadBothSides_MatchesDispatch(t *testing.T) {
	// nil handler / nil App: unchanged behaviour, no panic.
	// nil 处理器 / nil App：行为不变，不 panic。
	var nilHandler *WSHandler
	if !nilHandler.requestUploadBothSides(".DS_Store") {
		t.Fatal("nil handler must keep requesting (feature off)")
	}
	if !(&WSHandler{}).requestUploadBothSides(".DS_Store") {
		t.Fatal("nil App must keep requesting (feature off)")
	}

	// With a config, the handler method must agree with bothSidesAction(clientNewer=true)
	// for every path: this is the exact call the note/file/setting upload branches make.
	// 有配置时，处理器方法必须对每个路径与 bothSidesAction(clientNewer=true) 一致：
	// 这正是笔记 / 附件 / 配置上传分支实际发起的调用。
	for _, on := range []*bool{nil, boolPtr(false), boolPtr(true)} {
		cfg := &app.AppConfig{}
		cfg.App.SyncExcludeSystemJunk = on
		for _, path := range []string{"a/.DS_Store", "x/desktop.ini", "._a.md", "a/notes.md", ".obsidian/app.json"} {
			want := bothSidesAction(cfg, path, true) == syncBothSidesRequestUpload
			// Pure core, same expression the handler method evaluates with an App present.
			// 纯核心逻辑，与处理器方法在有 App 时计算的表达式相同。
			if got := shouldRequestUpload(cfg, path); got != want {
				t.Fatalf("path %q switchOn=%v: handler method core=%v, dispatch=%v", path, on, got, want)
			}
		}
	}
}
