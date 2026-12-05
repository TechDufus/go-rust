//~ E0423
struct Named {
    x: i32,
}
struct Tuple(i32);
struct Unit;
enum Kind {
    A,
}
trait Tr {}
mod m {
    pub fn f() {}
}

fn main() {
    let _ = Named; // E0423: struct with named fields is not a value
    let _ = Named(1); // E0423
    let _ = Tuple(1); // fine: tuple struct constructor
    let _ = Unit; // fine: unit struct
    let _ = Kind; // E0423: enum
    let _ = Tr; // E0423: trait
    let _ = m; // E0423: module
    let _ = u64; // E0423: builtin type
    m::f();
    let _ = (Named { x: 1 }.x, Kind::A);
}
