//~ E0308
// Const generic arguments of the wrong type, tuple patterns against a
// non-tuple or a tuple of another length, and or-pattern alternatives
// binding a name at different types.
fn get_flag<const FLAG: bool, const SHORT: char>() -> Option<char> { if FLAG { Some(SHORT) } else { None } }
fn generic<const N: u32>() {}
struct S<const L: usize> { arr: [u8; L] }
enum Blah { A(isize, isize, usize), B(isize, isize) }
fn main() {
    let _ = get_flag::<false, 0xFF>();
    let _ = get_flag::<7, 'c'>();
    generic::<{ true }>();
    let _ = S::<{ () }> { arr: [] };
    match 5u8 { (..) => {} }
    match 5u8 { (a, b) => {} }
    match (1, 2) { (a,) => {} }
    match Blah::A(1, 1, 2) {
        Blah::A(_, x, y) | Blah::B(x, y) => {}
    }
    // fine
    let _ = get_flag::<true, 'x'>();
    generic::<3>();
    generic::<{ 1 + 2 }>();
    let _ = S::<2> { arr: [1, 2] };
    match (1, 2) { (a, ..) => { let _ = a; } }
    match 5u8 { (x) => { let _ = x; } }
    match Blah::B(1, 2) { Blah::A(x, _, _) | Blah::B(x, _) => { let _ = x; } }
}
