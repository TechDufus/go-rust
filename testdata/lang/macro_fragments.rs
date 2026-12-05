// Interpolated fragments in positions the parser must accept.
trait Named {
    fn name(&self) -> &'static str;
}
struct Unit;
impl Named for Unit {
    fn name(&self) -> &'static str {
        "unit"
    }
}

// `$t:path` as a trait bound.
macro_rules! describe {
    ($t:path) => {
        fn describe<T: $t>(x: &T) -> &'static str {
            x.name()
        }
    };
}
describe!(Named);

// `const $b` / `async $b` with `$b:block`.
macro_rules! konst {
    ($b:block) => {
        const $b
    };
}

// Range patterns whose bounds are fragments.
macro_rules! bucket {
    ($v:expr, $lo:path, $hi:expr) => {
        match $v {
            $lo..=0 => "nonpositive",
            1..$hi => "small",
            $hi.. => "large",
        }
    };
}

// `$s:stmt` re-matched by an inner macro that also accepts `$p:pat`.
macro_rules! inner {
    ($p:pat) => {
        "pattern"
    };
    ($s:stmt) => {
        "statement"
    };
}
macro_rules! outer {
    ($s:stmt) => {
        inner!($s)
    };
}

// `$i:item` inside an impl block; `extern $abi:literal fn`.
macro_rules! method {
    ($i:item) => {
        impl Unit {
            $i
        }
    };
}
method!(
    fn double(&self, x: i32) -> i32 {
        2 * x
    }
);
macro_rules! abi_fn {
    ($abi:literal) => {
        extern $abi fn triple(x: i32) -> i32 {
            3 * x
        }
    };
}
abi_fn!("C");

fn main() {
    println!("{}", describe(&Unit));
    println!("{}", konst!({ 6 * 7 }));
    for v in [-3, 0, 5, 10, 99] {
        println!("{} {}", v, bucket!(v, i32::MIN, 10));
    }
    println!("{}", outer!(let x = 1));
    println!("{} {}", Unit.double(4), triple(5));
}
