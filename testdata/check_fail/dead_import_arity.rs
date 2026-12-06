// E0432 only: a name bound by an import that fails to resolve is not also
// checked for its number of generic arguments (rustc reports no E0107 at
// `Result<u8>` below, whatever std's own `Result` takes).
use std::nothere::Result;
mod m {
    use std::fmt::Result;
    pub fn h() -> Result { Ok(()) }
}
fn f() -> Result<u8> { loop {} }
fn main() {}
