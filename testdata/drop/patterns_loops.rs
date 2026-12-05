// Pattern bindings own what they move out; match arms, `if let`, `while let`,
// `for` loops and let-else drop their bindings at the end of their scope.
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

enum Shape {
    Circle(N),
    Rect { w: N, h: N },
    Nothing,
}

fn describe(s: Shape) -> i32 {
    match s {
        Shape::Circle(c) => {
            println!("circle {}", c.0);
            1
        }
        Shape::Rect { w, h: _ } => {
            println!("rect {}", w.0);
            2
        }
        Shape::Nothing => 0,
    }
}

fn first_word(v: Vec<N>) -> Option<N> {
    let mut it = v.into_iter();
    it.next()
}

fn parse(flag: bool) -> Option<N> {
    let Some(n) = (if flag { Some(N("parsed")) } else { None }) else {
        println!("let-else fallback");
        return None;
    };
    println!("let-else bound {}", n.0);
    Some(n)
}

fn main() {
    println!("== match by value");
    println!("{}", describe(Shape::Circle(N("circle"))));
    println!("{}", describe(Shape::Rect { w: N("rect.w"), h: N("rect.h") }));
    println!("{}", describe(Shape::Nothing));

    println!("== match on borrowed");
    {
        let s = Shape::Circle(N("borrowed"));
        match &s {
            Shape::Circle(c) => println!("saw {}", c.0),
            _ => {}
        }
        println!("after match");
    }

    println!("== match moves whole value");
    {
        let s = Some(N("whole"));
        match s {
            Some(inner) => println!("got {}", inner.0),
            None => {}
        }
        println!("after match");
    }

    println!("== if let and while let");
    {
        let mut stack = vec![N("s0"), N("s1"), N("s2")];
        while let Some(top) = stack.pop() {
            println!("popped {}", top.0);
        }
        println!("stack empty");
        if let Some(x) = Some(N("iflet")) {
            println!("matched {}", x.0);
        } else {
            println!("no match");
        }
        println!("after if let");
    }

    println!("== for loop");
    {
        for n in vec![N("f0"), N("f1"), N("f2")] {
            println!("iter {}", n.0);
        }
        println!("after for");
        for n in vec![N("b0"), N("b1"), N("b2")] {
            println!("iter {}", n.0);
            if n.0 == "b0" {
                break;
            }
        }
        println!("after break");
        for (i, n) in vec![N("e0"), N("e1")].into_iter().enumerate() {
            println!("enum {} {}", i, n.0);
        }
        println!("after enumerate");
        for (a, _) in vec![(N("d0"), N("d0x")), (N("d1"), N("d1x"))] {
            println!("destructure {}", a.0);
        }
        println!("after destructure");
    }

    println!("== into_iter consumption");
    {
        let v = vec![N("c0"), N("c1"), N("c2")];
        let first = first_word(v);
        println!("first {}", first.as_ref().map(|n| n.0).unwrap_or("-"));
    }

    println!("== ref patterns");
    {
        let pair = (N("pair0"), N("pair1"));
        let (ref a, ref b) = pair;
        println!("refs {} {}", a.0, b.0);
        let (x, ref y) = (N("mix0"), N("mix1"));
        println!("mixed {} {}", x.0, y.0);
    }

    println!("== let-else");
    {
        let a = parse(true);
        println!("a is_some {}", a.is_some());
        let b = parse(false);
        println!("b is_some {}", b.is_some());
    }

    println!("== option combinators");
    {
        let o = Some(N("mapped"));
        let len = o.map(|n| n.0.len());
        println!("len {:?}", len);
        let p: Option<N> = Some(N("filtered"));
        let q = p.filter(|n| n.0.len() > 100);
        println!("q is_none {}", q.is_none());
        let r: Result<N, N> = Err(N("err"));
        let s = r.unwrap_or_else(|e| {
            println!("handling {}", e.0);
            N("fallback")
        });
        println!("result {}", s.0);
    }
    println!("== done");
}
