//~ E0107
use std::cell::Cell;
use std::collections::hash_map::RandomState;
use std::collections::HashMap;
use std::sync::Arc;
struct Holder<'a> {
    a: Box<'a, u8>,
    b: Arc,
    c: &'a u8,
}
struct Two<T, U = u8>(T, U);
fn f1<T: Copy<u8>>(_: T) {}
fn f2<T: ?Sized<i32>>() {}
fn r() -> Result<()> {
    Ok(())
}
fn main() {
    let _: Cell<&str, u8> = Cell::new("");
    let _: Two<u8, u8, u8> = Two(1, 2);
    // fine: defaults, Rhs and allocator parameters
    let _: Two<u8> = Two(1, 2);
    let _: HashMap<u8, u8, RandomState> = HashMap::new();
    let _: std::collections::HashSet<u8, RandomState> = Default::default();
    let _: Box<dyn PartialEq<u8>> = Box::new(1u8);
    let _: std::fmt::Result = Ok(());
    let _: std::io::Result<u8> = Ok(1);
}
