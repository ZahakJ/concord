package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// dispatchMethods reads the method names Dispatch answers, and the arguments
// each takes, from this package's source: the case labels of dispatch's
// switch, and for each the argX(args, i) helpers and json.Unmarshal(args[i])
// calls it makes, named by the parameter of the Bridge method they feed.
func dispatchMethods(t *testing.T) (names []string, schema map[string][]RPCArg) {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	params := map[string][]string{}
	var dispatch *ast.FuncDecl
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil {
				continue
			}
			if fd.Name.Name == "dispatch" {
				dispatch = fd
			}
			var ns []string
			for _, p := range fd.Type.Params.List {
				for _, n := range p.Names {
					ns = append(ns, n.Name)
				}
				if len(p.Names) == 0 {
					ns = append(ns, "_")
				}
			}
			params[fd.Name.Name] = ns
		}
	}
	if dispatch == nil {
		t.Fatal("no dispatch method")
	}
	var sw *ast.SwitchStmt
	for _, st := range dispatch.Body.List {
		if s, ok := st.(*ast.SwitchStmt); ok {
			sw = s
		}
	}
	if sw == nil {
		t.Fatal("dispatch has no switch")
	}
	types := map[string]string{
		"argStr": "string", "argStrs": "[]string", "argInt": "int", "argInts": "[]int", "argInt64": "int64",
		"argBool": "bool", "argStrMap": "{string: string}", "argImportPolicy": "object",
		"argBookingConfig": "object", "argForumTags": "[]object",
	}
	argIndex := func(e ast.Expr) (int, bool) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.INT {
			return 0, false
		}
		n, err := strconv.Atoi(lit.Value)
		return n, err == nil
	}
	schema = map[string][]RPCArg{}
	for _, st := range sw.Body.List {
		cc := st.(*ast.CaseClause)
		// Variables filled from a raw argument: json.Unmarshal(args[i], &v).
		raw := map[string]int{}
		ast.Inspect(cc, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Unmarshal" {
				return true
			}
			ix, ok := call.Args[0].(*ast.IndexExpr)
			if !ok {
				return true
			}
			if id, ok := ix.X.(*ast.Ident); !ok || id.Name != "args" {
				return true
			}
			i, ok := argIndex(ix.Index)
			if u, isRef := call.Args[1].(*ast.UnaryExpr); ok && isRef {
				if v, ok := u.X.(*ast.Ident); ok {
					raw[v.Name] = i
				}
			}
			return true
		})
		var args []RPCArg
		set := func(i int, a RPCArg) {
			for len(args) <= i {
				args = append(args, RPCArg{})
			}
			if args[i].Name == "" {
				args[i] = a
			}
		}
		ast.Inspect(cc, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ps := params[sel.Sel.Name]
			name := func(j int) string {
				if j < len(ps) && ps[j] != "_" {
					return ps[j]
				}
				return fmt.Sprintf("arg%d", j)
			}
			for j, a := range call.Args {
				switch a := a.(type) {
				case *ast.CallExpr:
					id, ok := a.Fun.(*ast.Ident)
					if !ok || types[id.Name] == "" || len(a.Args) != 2 {
						continue
					}
					if i, ok := argIndex(a.Args[1]); ok {
						set(i, RPCArg{Name: name(j), Type: types[id.Name]})
					}
				case *ast.Ident:
					if i, ok := raw[a.Name]; ok {
						set(i, RPCArg{Name: name(j), Type: "json"})
					}
				}
			}
			return true
		})
		// argX helpers called outside a method call (SetProfile's birthday).
		ast.Inspect(cc, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); ok && types[id.Name] != "" && len(call.Args) == 2 {
				if i, ok := argIndex(call.Args[1]); ok {
					set(i, RPCArg{Name: fmt.Sprintf("arg%d", i), Type: types[id.Name]})
				}
			}
			return true
		})
		for _, e := range cc.List {
			lit, ok := e.(*ast.BasicLit)
			if !ok {
				t.Fatalf("dispatch case %v is not a string literal", e)
			}
			m, _ := strconv.Unquote(lit.Value)
			names = append(names, m)
			schema[m] = args
		}
	}
	sort.Strings(names)
	return names, schema
}

// Every method Dispatch answers is classified, in exactly one list, and the
// lists name nothing else. A new method fails here until it is placed.
func TestBotRPCClassification(t *testing.T) {
	names, schema := dispatchMethods(t)
	if len(names) < 300 {
		t.Fatalf("read only %d dispatch methods; the parser has lost the switch", len(names))
	}
	known := map[string]bool{}
	for _, m := range names {
		if known[m] {
			t.Errorf("%s: two dispatch cases", m)
		}
		known[m] = true
		_, human := humanOnly[m]
		switch {
		case botAllowed[m] && human:
			t.Errorf("%s is both bot-allowed and human-only", m)
		case !botAllowed[m] && !human:
			t.Errorf("%s is not classified: add it to botAllowed or humanOnly in botrpc.go", m)
		}
	}
	for m := range botAllowed {
		if !known[m] {
			t.Errorf("botAllowed names %s, which Dispatch does not answer", m)
		}
	}
	for m, why := range humanOnly {
		if !known[m] {
			t.Errorf("humanOnly names %s, which Dispatch does not answer", m)
		}
		if why == "" {
			t.Errorf("%s: human-only with no reason", m)
		}
	}

	// The argument list bots are shown is the one the source has.
	want := map[string][]RPCArg{}
	for m := range botAllowed {
		if a := schema[m]; len(a) > 0 {
			want[m] = a
		}
	}
	if os.Getenv("CONCORD_UPDATE_BOTRPC") == "1" {
		writeBotRPCArgs(t, want)
		return
	}
	if !reflect.DeepEqual(want, botRPCArgs) {
		for m := range want {
			if !reflect.DeepEqual(want[m], botRPCArgs[m]) {
				t.Errorf("%s: arguments %v, the table says %v", m, want[m], botRPCArgs[m])
			}
		}
		for m := range botRPCArgs {
			if _, ok := want[m]; !ok {
				t.Errorf("%s: the table lists arguments the source does not have", m)
			}
		}
		t.Error("botrpc_args.go is stale: CONCORD_UPDATE_BOTRPC=1 go test -run TestBotRPCClassification ./internal/bridge")
	}
}

func writeBotRPCArgs(t *testing.T, want map[string][]RPCArg) {
	var b bytes.Buffer
	b.WriteString("// Code generated by TestBotRPCClassification (CONCORD_UPDATE_BOTRPC=1); DO NOT EDIT.\n\npackage bridge\n\n")
	b.WriteString("// botRPCArgs are the positional arguments of each bot-allowed method that\n// takes any, read from dispatch.\nvar botRPCArgs = map[string][]RPCArg{\n")
	ms := make([]string, 0, len(want))
	for m := range want {
		ms = append(ms, m)
	}
	sort.Strings(ms)
	for _, m := range ms {
		fmt.Fprintf(&b, "\t%q: {", m)
		for i, a := range want[m] {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "{%q, %q}", a.Name, a.Type)
		}
		b.WriteString("},\n")
	}
	b.WriteString("}\n")
	src, err := format.Source(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("botrpc_args.go", src, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Each human-only method is refused before it runs. The Bridge has no
// session, so a call that got through would fail differently ("locked").
func TestBotRPCHumanOnlyRefused(t *testing.T) {
	b := &Bridge{}
	musts := []string{
		"RevealMnemonic", "ExportArchive", "ImportArchive", "ChangePassphrase", "AppLock", "SetAppLock",
		"Login", "Logout", "LinkOffer", "ConfirmLink", "RedeemLinkCode", "UnlinkDevice", "LinkedDevices",
		"ResetIdentity", "BeginWipe", "ConfirmWipe", "BeginStartOver", "RestoreFromMnemonic",
		"RegisterPush", "FileReadTicket", "CallRelayFor", "PageKey", "BrowseDir", "ScanChatExport",
		"ImportChatExport", "SaveLargeFile", "ApplyUpdate", "RestartApp", "SetBootstrap",
	}
	for _, m := range musts {
		if _, human := humanOnly[m]; !human {
			t.Errorf("%s must be human-only", m)
		}
	}
	for m := range humanOnly {
		_, err := b.DispatchBot(m, json.RawMessage(`["x","y","z","w"]`))
		if err == nil || !strings.Contains(err.Error(), "not open to bots") {
			t.Errorf("%s: %v", m, err)
		}
	}
	if _, err := b.DispatchBot("NoSuchMethod", nil); err == nil || !strings.Contains(err.Error(), "no such method") {
		t.Errorf("unknown method: %v", err)
	}
	// An allowed method reaches Dispatch, which finds no session.
	if _, err := b.DispatchBot("CreateChannel", json.RawMessage(`{"guildID":"g","name":"x"}`)); err == nil || strings.Contains(err.Error(), "not open") {
		t.Errorf("CreateChannel: %v", err)
	}
}

func TestBotArgsNamed(t *testing.T) {
	pos, err := botArgs("CreateChannel", json.RawMessage(`{"guildID":"g","name":"general","ctype":"","category":"c"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(pos)
	if string(got) != `["g","general","","c"]` {
		t.Fatalf("named: %s", got)
	}
	if _, err := botArgs("CreateChannel", json.RawMessage(`{"guildID":"g","name":"x","ctype":"","category":"","guild":"g"}`)); err == nil {
		t.Fatal("an unknown name was taken")
	}
	if pos, err = botArgs("CreateChannel", json.RawMessage(`["g","n","",""]`)); err != nil || len(pos) != 4 {
		t.Fatalf("positional: %d %v", len(pos), err)
	}
	if _, err := botArgs("Guilds", nil); err != nil {
		t.Fatalf("no arguments: %v", err)
	}
}

// Review 23. A bot's arguments are checked against the types "rpcs" shows:
// a wrong type, one left out, or one too many is refused before the call,
// where Dispatch would have read it as the zero value (an empty guild id).
func TestReview23ArgumentsAreCheckedBeforeTheCall(t *testing.T) {
	bad := map[string][]string{
		"RenameGuild": {`{"guildID": 12345, "name": "x"}`, `[{"id":"0123456789abcdef0123456789abcdef"}, "x"]`,
			`[]`, `{}`, `null`, `["g"]`, `{"name":"x"}`, `["g", "x", "extra"]`, `[null, "x"]`},
		"SetSlowMode":  {`["g", "c", "10"]`, `["g", "c", 1.5]`},
		"AssignRole":   {`["g", "f", "r", "true"]`},
		"SetForumTags": {`["g", "c", "not a list"]`, `["g", "c", ["not an object"]]`},
	}
	for method, cases := range bad {
		if ok, _ := BotRPC(method); !ok {
			t.Fatalf("%s should be open to bots for this test", method)
		}
		for _, raw := range cases {
			if _, err := botArgs(method, json.RawMessage(raw)); err == nil {
				t.Errorf("%s %s was taken", method, raw)
			}
		}
	}
	b := &Bridge{}
	if _, err := b.DispatchBot("RenameGuild", json.RawMessage(`{"name":"x"}`)); err == nil || !strings.Contains(err.Error(), "missing argument") {
		t.Fatalf("DispatchBot with no guild id: %v", err)
	}
	// What erases this device's data, or sets it, is the operator's.
	for _, m := range []string{"EmptyTrash", "SweepUnstampedAttachments", "SetGifSearchEnabled", "SetGameSearchEnabled", "SetLargeFileCeiling"} {
		if _, err := b.DispatchBot(m, json.RawMessage(`["0123456789abcdef0123456789abcdef"]`)); err == nil || !strings.Contains(err.Error(), "not open to bots") {
			t.Errorf("%s: %v", m, err)
		}
	}
	// Names that are not exactly a method's are closed.
	for _, m := range []string{"emptytrash", " EmptyTrash", "EmptyTrash ", "renameguild", "Login", "E2EForgeMirrored", ""} {
		if ok, _ := BotRPC(m); ok {
			t.Errorf("%q is open to bots", m)
		}
	}
}

// docs/BOTS-PARITY.md has a row for every method, and says "human only"
// exactly for the methods closed to bots.
func TestBotParityDocMatches(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "BOTS-PARITY.md"))
	if err != nil {
		t.Fatal(err)
	}
	names, _ := dispatchMethods(t)
	rows := map[string]string{}
	for _, l := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(l, "| `") {
			continue
		}
		cells := strings.Split(l, " | ")
		if len(cells) < 2 {
			continue
		}
		rows[strings.Trim(cells[0], "| `")] = cells[1]
	}
	for _, m := range names {
		bot, ok := rows[m]
		switch {
		case !ok:
			t.Errorf("BOTS-PARITY.md has no row for %s", m)
		case strings.HasPrefix(bot, "human only") != (humanOnly[m] != "") && !strings.HasPrefix(bot, "`"):
			t.Errorf("BOTS-PARITY.md: %s says %q", m, bot)
		case strings.HasPrefix(bot, "not yet"):
			t.Errorf("BOTS-PARITY.md: %s is still not yet", m)
		}
	}
}
