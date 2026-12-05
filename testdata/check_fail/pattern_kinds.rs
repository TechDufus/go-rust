//~ E0532 E0164 E0533 E0530
enum E { A, B(u8), S { x: u8 } }
struct T(u8);
struct U;
const C: u8 = 1;
static ST: u8 = 2;
mod f {
    pub fn bar() {}
    pub static X: u8 = 1;
}
fn param(ST: u8) {}
fn main() {
    match E::A {
        E::A(..) => {}
        E::B => {}
        E::S(_) => {}
        E::S => {}
        _ => {}
    }
    match 1u8 {
        C(_) => {}
        ST => {}
        f::X => {}
        _ => {}
    }
    match U {
        U(..) => {}
    }
    match T(1) {
        T => {}
    }
    match T(1) {
        self::T => {}
    }
    match () {
        f::bar => {}
    }
    let ST = 3;
    use E::B;
    match E::A {
        B => {}
        _ => {}
    }
    // fine: each item used with its own pattern shape, and fresh bindings
    // that shadow functions, unit structs and constants of other names
    match E::A {
        E::A => {}
        E::B(_) => {}
        E::S { .. } => {}
    }
    match 1u8 {
        C => {}
        bar => {
            let _ = bar;
        }
    }
    let U = U;
    let T(_) = T(1);
    let func = 1u8;
    let _ = func;
}
