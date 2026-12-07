use std::collections::HashSet;
use std::rc::Rc;
use std::sync::Arc;

struct Node {
    id: i32,
}

impl Node {
    fn rc_id(self: &Rc<Self>) -> (i32, usize, *const Self) {
        (self.id, Rc::strong_count(self), Rc::as_ptr(self))
    }

    fn arc_id(self: &Arc<Self>) -> (i32, usize) {
        (self.id, Arc::strong_count(self))
    }

    fn box_id(self: &Box<Self>) -> i32 {
        self.id * 10
    }
}

fn diverging_exit(fail: bool) -> String {
    if !fail {
        return String::from("ok");
    }
    std::process::exit(1);
}

fn diverging_match(x: Option<&str>) -> String {
    match x {
        Some(s) => s.to_string(),
        None => std::process::exit(2),
    }
}

fn main() {
    let a = Rc::new(Node { id: 1 });
    let b = Rc::new(Node { id: 2 });
    let a2 = Rc::clone(&a);

    let (aid, acnt, aptr) = a.rc_id();
    let (bid, bcnt, bptr) = b.rc_id();
    let (_, _, a2ptr) = a2.rc_id();
    println!("rc: a=({aid},{acnt}) b=({bid},{bcnt}) same={} diff={}", aptr == a2ptr, aptr != bptr);

    let mut visited: HashSet<*const Node> = HashSet::new();
    println!(
        "hashset: ins_a={} ins_a2={} ins_b={} len={}",
        visited.insert(aptr),
        visited.insert(a2ptr),
        visited.insert(bptr),
        visited.len()
    );

    let arc = Arc::new(Node { id: 7 });
    let _arc2 = Arc::clone(&arc);
    println!("arc: {:?}", arc.arc_id());

    let bx = Box::new(Node { id: 4 });
    println!("box: {}", bx.box_id());

    // Float byte conversions
    let f32_le = (-12.75_f32).to_le_bytes();
    let f32_be = (-12.75_f32).to_be_bytes();
    let f64_le = 3.141592653589793_f64.to_le_bytes();
    let f64_be = 3.141592653589793_f64.to_be_bytes();
    println!(
        "fbytes: {} {} {} {}",
        f32::from_le_bytes(f32_le),
        f32::from_be_bytes(f32_be),
        f64::from_le_bytes(f64_le),
        f64::from_be_bytes(f64_be),
    );

    println!("div: {} {}", diverging_exit(false), diverging_match(Some("yes")));
}
