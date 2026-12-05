// Locals drop in reverse declaration order, parameters after locals, shadowed
// bindings live to the end of their scope, aggregates drop their parts in
// declaration order.
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

struct Pair {
    first: N,
    second: N,
}

struct Wrapper {
    name: &'static str,
    inner: Pair,
    last: N,
}
impl Drop for Wrapper {
    fn drop(&mut self) {
        println!("drop Wrapper {}", self.name);
    }
}

enum E {
    Two(N, N),
    Named { a: N, b: N },
    Empty,
}

trait Speak {
    fn id(&self) -> &'static str;
}
struct Dog(N);
struct Cat(N);
impl Speak for Dog {
    fn id(&self) -> &'static str {
        "dog"
    }
}
impl Speak for Cat {
    fn id(&self) -> &'static str {
        "cat"
    }
}

fn params(a: N, b: N) {
    let _l1 = N("params.l1");
    let _l2 = N("params.l2");
    println!("in params {} {}", a.0, b.0);
}

struct Holder;
impl Holder {
    fn by_value(self, other: N) {
        let _l = N("by_value.local");
        println!("in by_value {}", other.0);
    }
}
impl Drop for Holder {
    fn drop(&mut self) {
        println!("drop Holder");
    }
}

fn main() {
    println!("== locals");
    {
        let _a = N("a");
        let _b = N("b");
        let _c = N("c");
        println!("end of block");
    }

    println!("== shadowing");
    {
        let x = N("x1");
        let x = N("x2");
        println!("shadowed {}", x.0);
    }

    println!("== params");
    params(N("p1"), N("p2"));

    println!("== by-value self");
    Holder.by_value(N("arg"));

    println!("== struct fields");
    {
        let _w = Wrapper {
            name: "w",
            inner: Pair { first: N("w.inner.first"), second: N("w.inner.second") },
            last: N("w.last"),
        };
    }

    println!("== tuple and array");
    {
        let _t = (N("t0"), N("t1"), N("t2"));
        let _arr = [N("arr0"), N("arr1"), N("arr2")];
    }

    println!("== enum payloads");
    {
        let _e1 = E::Two(N("two.0"), N("two.1"));
        let _e2 = E::Named { a: N("named.a"), b: N("named.b") };
        let _e3 = E::Empty;
    }

    println!("== vec");
    {
        let mut v = Vec::new();
        v.push(N("v0"));
        v.push(N("v1"));
        v.push(N("v2"));
        println!("len {}", v.len());
    }

    println!("== boxed");
    {
        let b: Box<N> = Box::new(N("boxed"));
        let bd: Vec<Box<dyn Speak>> = vec![Box::new(Dog(N("dog"))), Box::new(Cat(N("cat")))];
        for s in bd.iter() {
            println!("speak {}", s.id());
        }
        println!("box holds {}", b.0);
    }

    println!("== nested blocks");
    {
        let _outer = N("outer");
        {
            let _inner = N("inner");
            println!("inner scope");
        }
        println!("after inner");
    }
    println!("== done");
}
