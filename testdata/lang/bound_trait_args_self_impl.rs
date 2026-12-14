// A bound with trait arguments (`s: impl IntoReset<char>`, clap's
// `Arg::short`) is met by an impl naming them through `Self`
// (`impl IntoReset<Self> for char`) and by impls generic over them
// (`impl<A> Thing<A> for isize`): neither is another instance of the trait.
#[derive(Debug)]
enum Reset<T> {
    Value(T),
    Reset,
}

trait IntoReset<T> {
    fn into_reset(self) -> Reset<T>;
}

impl IntoReset<Self> for char {
    fn into_reset(self) -> Reset<char> {
        Reset::Value(self)
    }
}

impl IntoReset<char> for Option<char> {
    fn into_reset(self) -> Reset<char> {
        match self {
            Some(c) => Reset::Value(c),
            None => Reset::Reset,
        }
    }
}

fn short(s: impl IntoReset<char>) -> Reset<char> {
    s.into_reset()
}

trait Thing<A> {
    fn foo(&self) -> Option<A>;
}

impl<A> Thing<A> for isize {
    fn foo(&self) -> Option<A> {
        None
    }
}

fn foo_func<A, B: Thing<A>>(x: B) -> Option<A> {
    x.foo()
}

fn main() {
    println!("{:?}", short('v'));
    println!("{:?}", short(None::<char>));
    let x: Option<f64> = foo_func(0);
    println!("{:?}", x);
}
