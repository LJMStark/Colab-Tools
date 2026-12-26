package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/core"
)

// TestServiceLockedMethodsDoNotReenterLock statically prevents tray-callback deadlocks:
// notifyUI, ShowToast, and SendNotification acquire Service.mu internally (e.g. via TrayLiveStatus),
// which unit tests without a tray callback cannot observe at runtime.
func TestServiceLockedMethodsDoNotReenterLock(t *testing.T) {
	forbidden := map[string]bool{
		"notifyUI":              true,
		"ShowToast":             true,
		"showProblem":           true,
		"ShowProblem":           true,
		"ShowProblemWithDetail": true,
		"SendNotification":      true,
	}

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob *.go: %v", err)
	}
	fset := token.NewFileSet()
	callsByMethod := map[string]map[string]token.Pos{}
	var lockedMethods []string

	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !isServiceReceiver(fn) {
				continue
			}
			mName := fn.Name.Name
			if strings.HasSuffix(mName, "Locked") {
				lockedMethods = append(lockedMethods, mName)
			}
			calleeSet := map[string]token.Pos{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if target := receiverMethodCall(call, recvName(fn)); target != "" {
					if _, exists := calleeSet[target]; !exists {
						calleeSet[target] = call.Pos()
					}
				}
				return true
			})
			callsByMethod[mName] = calleeSet

			// Also check path-sensitive s.mu.Lock()/RLock() spans within the method body.
			checkBlockLockReentry(t, fset, fn.Body.List, recvName(fn), mName, forbidden, false, false)
		}
	}

	if len(lockedMethods) == 0 {
		t.Fatal("expected at least one *Locked method on *Service")
	}

	for _, start := range lockedMethods {
		visited := map[string]bool{start: true}
		var dfs func(cur string, trail []string)
		dfs = func(cur string, trail []string) {
			for callee, pos := range callsByMethod[cur] {
				if forbidden[callee] {
					p := fset.Position(pos)
					t.Errorf("%s:%d: locked method %s reaches %s (path: %s -> %s); unlock Service.mu before notifying UI",
						p.Filename, p.Line, start, callee, strings.Join(trail, " -> "), callee)
					continue
				}
				if !visited[callee] {
					visited[callee] = true
					dfs(callee, append(trail, callee))
				}
			}
		}
		dfs(start, []string{start})
	}
}

func checkBlockLockReentry(t *testing.T, fset *token.FileSet, stmts []ast.Stmt, recv, method string, forbidden map[string]bool, locked, deferLocked bool) (outLocked bool, terminated bool) {
	t.Helper()
	if recv == "" {
		return locked, false
	}
	inspectExprs := func(node ast.Node) {
		if node == nil || (!locked && !deferLocked) {
			return
		}
		ast.Inspect(node, func(n ast.Node) bool {
			switch n.(type) {
			case *ast.GoStmt, *ast.FuncLit:
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if target := receiverMethodCall(call, recv); forbidden[target] {
				p := fset.Position(call.Pos())
				t.Errorf("%s:%d: %s calls %s.%s while holding %s.mu", p.Filename, p.Line, method, recv, target, recv)
			}
			return true
		})
	}
	for _, stmt := range stmts {
		switch s := stmt.(type) {
		case *ast.DeferStmt:
			if isMuCall(s.Call, recv, "Unlock") || isMuCall(s.Call, recv, "RUnlock") {
				deferLocked = true
			}
		case *ast.ExprStmt:
			if call, ok := s.X.(*ast.CallExpr); ok {
				if isMuCall(call, recv, "Lock") || isMuCall(call, recv, "RLock") {
					locked = true
					continue
				}
				if isMuCall(call, recv, "Unlock") || isMuCall(call, recv, "RUnlock") {
					locked = false
					continue
				}
			}
			inspectExprs(s.X)
		case *ast.GoStmt:
			continue
		case *ast.ReturnStmt:
			inspectExprs(s)
			return locked, true
		case *ast.BlockStmt:
			nl, term := checkBlockLockReentry(t, fset, s.List, recv, method, forbidden, locked, deferLocked)
			locked = nl
			if term {
				return locked, true
			}
		case *ast.IfStmt:
			inspectExprs(s.Init)
			inspectExprs(s.Cond)
			thenLocked, thenTerm := checkBlockLockReentry(t, fset, s.Body.List, recv, method, forbidden, locked, deferLocked)
			elseLocked, elseTerm := locked, false
			if s.Else != nil {
				switch eb := s.Else.(type) {
				case *ast.BlockStmt:
					elseLocked, elseTerm = checkBlockLockReentry(t, fset, eb.List, recv, method, forbidden, locked, deferLocked)
				case *ast.IfStmt:
					elseLocked, elseTerm = checkBlockLockReentry(t, fset, []ast.Stmt{eb}, recv, method, forbidden, locked, deferLocked)
				}
			}
			switch {
			case thenTerm && elseTerm:
				return locked, true
			case thenTerm:
				locked = elseLocked
			case elseTerm:
				locked = thenLocked
			default:
				locked = thenLocked && elseLocked
			}
		case *ast.SwitchStmt:
			inspectExprs(s.Init)
			inspectExprs(s.Tag)
			allTerm := false
			hasDefault := false
			fallthroughLocked := locked
			firstOpen := true
			for _, cc := range s.Body.List {
				cl, ok := cc.(*ast.CaseClause)
				if !ok {
					continue
				}
				if cl.List == nil {
					hasDefault = true
				}
				for _, e := range cl.List {
					inspectExprs(e)
				}
				clLocked, clTerm := checkBlockLockReentry(t, fset, cl.Body, recv, method, forbidden, locked, deferLocked)
				if !clTerm {
					if firstOpen {
						fallthroughLocked = clLocked
						firstOpen = false
					} else {
						fallthroughLocked = fallthroughLocked && clLocked
					}
				}
			}
			if hasDefault && firstOpen {
				allTerm = true
			}
			if allTerm {
				return locked, true
			}
			if !firstOpen {
				locked = fallthroughLocked
			}
		case *ast.ForStmt:
			inspectExprs(s.Init)
			inspectExprs(s.Cond)
			inspectExprs(s.Post)
			checkBlockLockReentry(t, fset, s.Body.List, recv, method, forbidden, locked, deferLocked)
		case *ast.RangeStmt:
			inspectExprs(s.X)
			checkBlockLockReentry(t, fset, s.Body.List, recv, method, forbidden, locked, deferLocked)
		default:
			inspectExprs(s)
		}
	}
	return locked, false
}

func isServiceReceiver(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return false
	}
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	ident, ok := star.X.(*ast.Ident)
	return ok && ident.Name == "Service"
}

func recvName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) != 1 || len(fn.Recv.List[0].Names) == 0 {
		return ""
	}
	return fn.Recv.List[0].Names[0].Name
}

func receiverMethodCall(call *ast.CallExpr, recv string) string {
	if recv == "" {
		return ""
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != recv {
		return ""
	}
	return sel.Sel.Name
}

func isMuCall(call *ast.CallExpr, recv, op string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != op {
		return false
	}
	muSel, ok := sel.X.(*ast.SelectorExpr)
	if !ok || muSel.Sel.Name != "mu" {
		return false
	}
	id, ok := muSel.X.(*ast.Ident)
	return ok && id.Name == recv
}

// TestSessionLockedFieldsParity enforces that every locked session profile field on core.AccountRuntimeState
// stays wired across HistoryRecord, buildInFlightRecordLocked, applyServerSnapshotLocked, handlePostAllocation,
// and core.SessionEffectiveProfile.
func TestSessionLockedFieldsParity(t *testing.T) {
	// Non-profile telemetry / billing bookkeeping fields with a "Session" prefix.
	nonLockedFields := map[string]bool{
		"Sessions":                  true,
		"SessionStartedAt":          true,
		"SessionUptimeSec":          true,
		"SessionStartBalance":       true,
		"SessionStartBalanceValid":  true,
		"SessionEstimatedCU":        true,
		"SessionLastSampleAt":       true,
		"SessionAdopted":            true,
		"SessionMaxAssignments":     true,
		"SessionMeasuredSingleRate": true,
		"SessionFallbackUsed":       true,
		"SessionModelDowngraded":    true,
		"SessionUsedStandardRAM":    true,
		"SessionNewVideoCount":      true,
		"SessionOutputs":            true,
		"SessionIsVideoComfy":       true,
		"SessionLocked":             true,
	}
	// Locked metadata fields not copied into AccountProfile by SessionEffectiveProfile.
	metaOnlyLockedFields := map[string]bool{
		"SessionProfileComplete": true,
		"SessionMatchedRuleID":   true,
		"SessionAllocatedOpt":    true,
	}

	rtType := reflect.TypeFor[core.AccountRuntimeState]()
	histType := reflect.TypeFor[core.HistoryRecord]()
	histFields := map[string]bool{}
	for i := range histType.NumField() {
		histFields[histType.Field(i).Name] = true
	}

	watchdogRefs := collectFuncFieldRefs(t, "service_watchdog.go")
	deployRefs := collectFuncFieldRefs(t, "service_deploy.go")
	coreRefs := collectFuncFieldRefs(t, filepath.Join("..", "core", "types.go"))

	buildInFlight := watchdogRefs["buildInFlightRecordLocked"]
	applySnapshot := watchdogRefs["applyServerSnapshotLocked"]
	postAlloc := deployRefs["handlePostAllocation"]
	redeploySwitch := deployRefs["redeploySwitchedMode"]
	effProfile := coreRefs["SessionEffectiveProfile"]

	checked := 0
	for i := range rtType.NumField() {
		name := rtType.Field(i).Name
		if !strings.HasPrefix(name, "Session") || nonLockedFields[name] {
			continue
		}
		checked++
		if !histFields[name] {
			t.Errorf("AccountRuntimeState.%s missing matching field on core.HistoryRecord", name)
		}
		if buildInFlight[name] == 0 {
			t.Errorf("AccountRuntimeState.%s not referenced in buildInFlightRecordLocked", name)
		}
		if applySnapshot[name] < 3 {
			t.Errorf("AccountRuntimeState.%s referenced %d times in applyServerSnapshotLocked (want >=3 for restore, fresh-lock, and offline clear)", name, applySnapshot[name])
		}
		if postAlloc[name] == 0 {
			t.Errorf("AccountRuntimeState.%s not referenced in handlePostAllocation", name)
		}
		if name != "SessionAllocatedOpt" && redeploySwitch[name] == 0 {
			t.Errorf("AccountRuntimeState.%s not referenced in redeploySwitchedMode (switching mode in-place must overwrite or clear prior locked fields)", name)
		}
		if !metaOnlyLockedFields[name] && effProfile[name] == 0 {
			t.Errorf("AccountRuntimeState.%s not copied in core.SessionEffectiveProfile", name)
		}
	}
	if checked < 15 {
		t.Fatalf("expected >=15 locked Session* fields, checked %d", checked)
	}
}

func collectFuncFieldRefs(t *testing.T, path string) map[string]fieldRefCounts {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	out := map[string]fieldRefCounts{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		counts := fieldRefCounts{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				counts[x.Sel.Name]++
			case *ast.KeyValueExpr:
				if id, ok := x.Key.(*ast.Ident); ok {
					counts[id.Name]++
				}
			}
			return true
		})
		out[fn.Name.Name] = counts
	}
	return out
}

type fieldRefCounts map[string]int
