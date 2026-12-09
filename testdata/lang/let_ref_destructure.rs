// `let ref (mut) x = e` borrows a place, or a temporary holding an rvalue
// (`let ref mut x = &*x` rebinds a copy, leaving the outer x alone; the
// initializer names the outer x, so writing through the new one is no
// conflict);
// destructuring assignment into a single-variant enum; an unsuffixed float
// literal passed for a generic parameter takes the one float type
// implementing its bound.
trait Stringify {
    fn to_string(&self) -> String;
}

impl Stringify for u32 {
    fn to_string(&self) -> String {
        format!("u32: {}", *self)
    }
}

impl Stringify for f32 {
    fn to_string(&self) -> String {
        format!("f32: {}", *self)
    }
}

fn print<T: Stringify>(x: T) -> String {
    x.to_string()
}

enum E<S, T> {
    One(S, T),
}

fn main() {
    let x: &'static str = "x";
    {
        let y = "y".to_string();
        let ref mut x = &*x;
        *x = &*y;
        // The initializer's `x` is the outer one: no loan of the new x.
        println!("{}", x);
    }
    println!("{}", x);
    let mut v = vec![1, 2];
    {
        let ref mut r = v;
        r.push(3);
    }
    println!("{:?}", v);
    let s = String::from("s");
    let ref t = s;
    println!("{} {}", t, s);
    let ref u = 5 + 1;
    println!("{}", *u + 1);

    let (mut a, mut b);
    E::One(a, b) = E::One(7, 8);
    println!("{} {}", a, b);
    E::One(_, a) = E::One(0, 9);
    b += 1;
    println!("{} {}", a, b);

    println!("{} | {}", print(5), print(5.5));
}
