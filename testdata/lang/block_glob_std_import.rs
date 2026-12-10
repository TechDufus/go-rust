// Std functions brought in by a glob import (`use std::mem::*;`) in a block
// or fn body call the std function; `cmp::min` / `cmp::max` on strs and
// user Ord types (max keeps the second operand on ties, min the first).
fn rotate(v: &mut Vec<u8>) -> u8 {
    use std::mem::*;
    let first = replace(&mut v[0], 9);
    let mut tail = take(&mut v[1]);
    swap(&mut tail, &mut v[2]);
    v[1] = tail;
    first
}

#[derive(PartialEq, Eq)]
struct K(u8, &'static str);
impl PartialOrd for K {
    fn partial_cmp(&self, o: &K) -> Option<std::cmp::Ordering> {
        Some(self.cmp(o))
    }
}
impl Ord for K {
    fn cmp(&self, o: &K) -> std::cmp::Ordering {
        self.0.cmp(&o.0)
    }
}

fn main() {
    let mut x = 5;
    let mut y = 7;
    {
        use std::mem::*;
        swap(&mut x, &mut y);
    }
    println!("{} {}", x, y);
    let mut v = vec![1, 2, 3];
    let f = rotate(&mut v);
    println!("{} {:?}", f, v);
    {
        use std::cmp::*;
        println!("{} {}", max(3, 8), min("b", "a"));
        let (a, b) = (K(1, "first"), K(1, "second"));
        println!("{} {}", max(a, b).1, min(K(2, "x"), K(2, "y")).1);
        println!("{}", max(String::from("ab"), String::from("b")));
    }
}
