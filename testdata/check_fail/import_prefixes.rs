// E0432: use paths whose prefix is not a module (a struct, type alias,
// function or variant; for `{self}`, globs and empty `{}` also the last
// segment), a module glob-imported into itself (reported at the start of
// the path), and missing root modules of std.
#![allow(unused_imports, dead_code)]
struct S;
impl S { fn new() -> S { S } const BAR: u8 = 0; }
type Alias = S;
enum E { V }
mod foo { pub fn f() {} pub struct Foo; }
use S::{};
use S::new;
use Alias::*;
use foo::f::{self};
use foo::Foo::BAR;
use E::V::{self};
use nonexistent_module::{};
use std::bar::{foo1, foo2};
use crate::foo::missing;
mod m { use self::*; }
mod n { pub mod o { use crate::n::o::*; } }
// fine: enum prefixes, modules, std modules, renames, globs into a block,
// and an import that names its own prefix
use E::V;
use foo::{f, Foo};
use std::collections::HashMap;
use self::foo::{self as foo2};
use E::*;
mod p { pub enum Same { Same } }
use p::*;
use Same::Same;
fn main() {
    use self::*;
    let _ = HashMap::<u8, u8>::new();
}
