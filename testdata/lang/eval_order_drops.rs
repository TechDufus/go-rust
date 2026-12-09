// Evaluation order and temporary lifetimes: an assignment evaluates its
// value before an assignee expression with effects; `let _ = value;` drops
// the value at once; temporaries of an `if` / `while` condition are dropped
// when the condition has been evaluated (each loop iteration drops its own).
static mut DROPS: u32 = 0;

struct D;

impl Drop for D {
    fn drop(&mut self) {
        unsafe { DROPS += 1 }
    }
}

impl D {
    fn yes(&self) -> bool {
        true
    }
}

fn make() -> Box<D> {
    Box::new(D)
}

fn drops() -> u32 {
    unsafe { DROPS }
}

fn main() {
    let mut x = &1;
    let y = &mut &2;
    let z = &3;
    *{
        x = z;
        &mut *y
    } = x;
    println!("{} {}", x, y);

    let _ = D;
    println!("{}", drops());
    let _ = D {};
    println!("{}", drops());

    let mut i = 0;
    while make().yes() {
        i += 1;
        println!("iter {} drops {}", i, drops());
        if i == 3 {
            break;
        }
    }
    if make().yes() {
        println!("if drops {}", drops());
    }
}
