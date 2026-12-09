// Explicit `self` types (`self: &mut Self`, `self: Rc<Self>`) adapt the
// receiver at the call site; statics and consts holding fn pointers or
// closures are called directly (`F(2)`).
use std::rc::Rc;

struct Foo {
    x: i32,
}

impl Foo {
    fn by_rc_ref(self: &Rc<Self>) -> i32 {
        self.x
    }
    fn by_rc(self: Rc<Self>) -> i32 {
        self.x + 1
    }
    fn bump(self: &mut Foo, n: i32) -> i32 {
        self.x += n;
        self.x
    }
}

fn f(x: isize) -> isize {
    x
}

fn g(x: isize) -> isize {
    2 * x
}

static F: fn(isize) -> isize = f;
static mut G: fn(isize) -> isize = f;
const H: fn(u8) -> u8 = |v: u8| v + 1;
static PLUS_ONE: &(dyn Fn(i32) -> i32 + Sync) = &|x: i32| x + 1;

fn main() {
    let r = Rc::new(Foo { x: 3 });
    println!("{} {}", r.by_rc_ref(), r.clone().by_rc());
    let mut m = Foo { x: 1 };
    println!("{}", m.bump(4));
    println!("{} {} {}", F(42), H(9), PLUS_ONE(2));
    unsafe {
        G = g;
        println!("{}", G(21));
    }
}
