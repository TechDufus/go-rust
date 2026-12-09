// Const generic arguments from a turbofish on methods and associated fns,
// a trait's const parameters seen by its default methods (from the impl's
// trait arguments, else the parameter default), and a struct's const
// parameter default.
const L: usize = 4;

struct R;

impl R {
    fn method<const N: u8>(&self) -> u8 {
        N
    }
    fn assoc<const N: usize>() -> usize {
        N + 1
    }
}

trait T {
    fn test<const A: i32>(&self) -> i32 {
        A
    }
}

impl T for R {}

trait Print<const N: usize> {
    fn print(&self) -> usize {
        N
    }
}

struct Printer;

impl Print<L> for Printer {}

trait Dflt<const N: u8 = 12, const M: u8 = N> {
    fn get(&self) -> (u8, u8) {
        (N, M)
    }
}

impl Dflt for u32 {}
impl Dflt<2> for bool {}

pub struct ConstDefault<const N: usize = 3>;

impl<const N: usize> ConstDefault<N> {
    fn foo(self) -> usize {
        N
    }
}

impl ConstDefault {
    fn new() -> Self {
        ConstDefault
    }
}

fn main() {
    println!("{} {}", R.method::<7u8>(), R::assoc::<9>());
    println!("{} {}", R.test::<8i32>(), R.test::<-3i32>());
    println!("{}", Printer.print());
    println!("{:?} {:?}", 5u32.get(), true.get());
    println!("{}", ConstDefault::new().foo());
}
