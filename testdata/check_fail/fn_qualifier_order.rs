// Fn qualifiers must come as `const async unsafe/safe extern "abi" fn`;
// rustc recovers from each misplaced one, except a non-`fn` keyword after
// `extern "abi"` (taken as an extern block), where parsing stops.
const async unsafe extern "C" fn b1() {}
const unsafe fn b2() {}
async unsafe fn b3() {}
unsafe extern "C" fn b4() {}
pub const unsafe extern "C" fn b5() {}
unsafe async fn a1() {}
unsafe const fn a2() {}
extern "C" unsafe fn a3() {}
extern unsafe fn a4() {}
async unsafe const fn a5() {}
const async const fn a6() {}
extern "C" const unsafe fn a7() {}
fn not_parsed(x) {}
fn main() {}
