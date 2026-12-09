// `<T as Tr<A>>::Out` selects the impl by its trait arguments: a type may
// implement a generic trait several times (typenum's `Add<B0>` / `Add<U>`).
// All valid: the first impl of the trait is not the answer.
use std::ops::Add;

struct Zero;
struct One;
struct Two;

impl Add<Zero> for Zero {
    type Output = Zero;
    fn add(self, _: Zero) -> Zero {
        Zero
    }
}
impl Add<One> for Zero {
    type Output = One;
    fn add(self, _: One) -> One {
        One
    }
}
impl Add<One> for One {
    type Output = Two;
    fn add(self, _: One) -> Two {
        Two
    }
}

trait Name {
    const N: &'static str;
}
impl Name for Zero {
    const N: &'static str = "zero";
}
impl Name for One {
    const N: &'static str = "one";
}
impl Name for Two {
    const N: &'static str = "two";
}

type Sum<A, B> = <A as Add<B>>::Output;

fn name<T: Name>(_: &T) -> &'static str {
    T::N
}

fn main() {
    // Fine: each projection picks the impl matching its trait argument.
    let a: <Zero as Add<One>>::Output = One;
    let b: Sum<Zero, Zero> = Zero;
    let c: Sum<Sum<Zero, One>, One> = Two;
    println!("{} {} {}", name(&a), name(&b), name(&c));
}
