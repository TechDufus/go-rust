// A generic associated type with a const parameter named through a projection
// (tokio's join!: `<S as RotatorSelect>::Rotator::<{N}>::default()`), and a
// derived Default of a const-generic struct keeping its const argument.
trait RotatorSelect {
    type Rotator<const COUNT: u32>: Default;
}

struct SelectNormal;
struct SelectBiased;

impl RotatorSelect for SelectNormal {
    type Rotator<const COUNT: u32> = Rotator<COUNT>;
}

impl RotatorSelect for SelectBiased {
    type Rotator<const COUNT: u32> = BiasedRotator;
}

#[derive(Default, Debug)]
struct Rotator<const COUNT: u32> {
    next: u32,
}

impl<const COUNT: u32> Rotator<COUNT> {
    fn num_skip(&mut self) -> u32 {
        let n = self.next;
        self.next += 1;
        if self.next == COUNT {
            self.next = 0;
        }
        n
    }
}

#[derive(Default, Debug)]
struct BiasedRotator {}

impl BiasedRotator {
    fn num_skip(&mut self) -> u32 {
        0
    }
}

macro_rules! rot {
    ($sel:ty, $($total:tt)*) => {{
        let mut r = <$sel as RotatorSelect>::Rotator::<{ $($total)* }>::default();
        let mut v = Vec::new();
        for _ in 0..5 {
            v.push(r.num_skip());
        }
        v
    }};
}

fn main() {
    println!("{:?}", rot!(SelectNormal, 0 + 1 + 1 + 1));
    println!("{:?}", rot!(SelectBiased, 0 + 1 + 1));
    let mut r = <SelectNormal as RotatorSelect>::Rotator::<2>::default();
    println!("{} {} {}", r.num_skip(), r.num_skip(), r.num_skip());
    defaults();
}

#[derive(Default, Debug)]
struct Rotator2<const COUNT: u32> {
    next: u32,
}

impl<const COUNT: u32> Rotator2<COUNT> {
    fn count(&self) -> u32 {
        COUNT
    }
}

fn defaults() {
    let r = Rotator2::<3>::default();
    println!("{}", r.count());
    let r: Rotator2<4> = Default::default();
    println!("{}", r.count());
    let r = Rotator2::<5> { next: 0 };
    println!("{} {}", r.count(), r.next);
}
