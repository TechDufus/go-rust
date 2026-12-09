// `break` / `continue` drop the locals of the loop body scopes they leave
// (`break value` moves its local out instead), so a value moved later in
// the body is dropped on the early-exit path.
struct A(&'static str);

impl Drop for A {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    let mut cnt = 0;
    for i in 0..3 {
        let a = A("for");
        if i == 1 {
            break;
        }
        drop(a);
        cnt += 1;
    }
    let r = loop {
        let x = A("kept");
        let y = A("y");
        if cnt > 0 {
            break x;
        }
        drop(y);
    };
    println!("got {}", r.0);
    'outer: loop {
        let o = A("outer");
        loop {
            let i = A("inner");
            if o.0.len() > 1 {
                break 'outer;
            }
            drop(i);
        }
    }
    let mut n = 0;
    while n < 3 {
        let c = A("cont");
        n += 1;
        if n < 3 {
            continue;
        }
        drop(c);
    }
    println!("end");
}
