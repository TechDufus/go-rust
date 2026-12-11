// A fn-body `use St::*` brings variant `Group` into the block scope, which
// shadows the module-level `struct Group` in patterns and expressions there
// (regex-syntax ParserI::pop_group); outside the fn the struct is meant.
struct Group {
    n: u8,
}

enum St {
    Group { concat: u8 },
    Alt(u8),
}

fn f(s: St) -> u8 {
    use self::St::*;
    match s {
        Group { concat } => concat,
        Alt(a) => a,
    }
}

fn main() {
    let g = Group { n: 1 };
    println!("{} {} {}", g.n, f(St::Group { concat: 2 }), f(St::Alt(3)));
}
