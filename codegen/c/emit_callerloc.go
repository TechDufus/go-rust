package cgen

import (
	"fmt"
	"strings"

	"github.com/TechDufus/go-rust/mir"
)

// emitCallerLocIntrinsic emits the #[track_caller] location slot intrinsics:
// `caller_loc_set` stores a call site's file / line / column, and the
// `caller_loc_*` readers copy them into a tracked function's locals. The
// stores are dropped from programs without a tracked function.
func (e *emitter) emitCallerLocIntrinsic(out *strings.Builder, fn *mir.Function, rv mir.Rvalue, dst string) bool {
	switch rv.Intrinsic {
	case "caller_loc_set":
		if e.anyTracked {
			fmt.Fprintf(out, "    gr_caller_file = %s; gr_caller_line = %s; gr_caller_col = %s;\n",
				e.emitOp(fn, rv.Elems[0]), e.emitOp(fn, rv.Elems[1]), e.emitOp(fn, rv.Elems[2]))
		}
	case "caller_loc_file":
		fmt.Fprintf(out, "    %s = gr_caller_file;\n", dst)
	case "caller_loc_line":
		fmt.Fprintf(out, "    %s = gr_caller_line;\n", dst)
	case "caller_loc_col":
		fmt.Fprintf(out, "    %s = gr_caller_col;\n", dst)
	default:
		return false
	}
	return true
}
