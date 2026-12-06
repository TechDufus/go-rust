package interp

import "github.com/TechDufus/go-rust/syntax"

// dangling_pointers_from_temporaries (also under its old name
// temporary_cstring_as_ptr): `.as_ptr()` / `.as_mut_ptr()` called on a
// temporary owning value (`String::new().as_ptr()`), which is dropped at
// the end of the statement. A call written directly as an argument is not
// judged (the pointer is used within the statement), as in rustc.

var danglingOwners = map[string]bool{
	"String": true, "Vec": true, "CString": true, "Box": true, "Cell": true,
	"UnsafeCell": true, "SyncUnsafeCell": true, "MaybeUninit": true,
}

func (ck *checker) danglingTemp(e *syntax.MethodCallExpr, recv *Ty, isArg bool) {
	if isArg || e.Method != "as_ptr" && e.Method != "as_mut_ptr" || !recv.known() {
		return
	}
	switch x := unparenExpr(e.Recv).(type) {
	case *syntax.CallExpr, *syntax.MethodCallExpr, *syntax.MacroExpr, *syntax.BuiltinExpr, *syntax.BinaryExpr:
	case *syntax.BlockExpr:
		if x.Const {
			return // promoted to a static
		}
	default:
		return // a place, or a value kept alive elsewhere
	}
	d := recv.Def
	if d == nil || d.Mod == nil || d.Mod.Crate != ck.in.g.std || !danglingOwners[d.Name] {
		switch d {
		case stringDef, vecDef, boxDef:
		default:
			return
		}
	}
	if d == boxDef && !(recv.arg(0).known() && (recv.arg(0).Def == sliceDef || recv.arg(0).Def == strDef)) {
		return // Box<T> has no as_ptr of its own
	}
	if !ck.lintDenied("dangling_pointers_from_temporaries") && !ck.lintDenied("temporary_cstring_as_ptr") {
		return
	}
	ck.errorf(e.Pos, "", "this creates a dangling pointer because temporary `%s` is dropped at end of statement", diagTypeName(recv))
}
