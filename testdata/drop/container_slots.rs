use std::collections::HashMap;
struct N(&'static str);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

struct Holder {
    slots: Vec<Option<N>>,
    one: Option<N>,
}

fn main() {
    println!("== vec of none");
    {
        let mut v: Vec<Option<N>> = vec![None, None];
        v[1] = Some(N("v1"));
        println!("assigned");
    }
    println!("== array of none");
    {
        let mut a: [Option<N>; 3] = [None, None, None];
        a[2] = Some(N("a2"));
        a[0] = Some(N("a0"));
        println!("assigned");
    }
    println!("== struct with nones");
    {
        let mut h = Holder { slots: vec![None, None], one: None };
        h.slots[0] = Some(N("h.slot0"));
        h.one = Some(N("h.one"));
        println!("assigned");
    }
    println!("== box none");
    {
        let mut b: Box<Option<N>> = Box::new(None);
        *b = Some(N("boxed-none"));
        println!("assigned");
    }
    println!("== tuple none");
    {
        let mut t: (i32, Option<N>) = (1, None);
        t.1 = Some(N("t.1"));
        println!("assigned");
    }
    println!("== empty hashmap");
    {
        let mut m: HashMap<i32, N> = HashMap::new();
        m.insert(1, N("m1"));
        println!("inserted");
    }
    println!("== nested option");
    {
        let mut o: Option<Option<N>> = Some(None);
        if let Some(inner) = o.as_mut() {
            *inner = Some(N("nested"));
        }
        println!("assigned");
    }
    println!("== vec of vec");
    {
        let mut vv: Vec<Vec<N>> = vec![vec![], vec![]];
        vv[1].push(N("vv"));
        println!("pushed");
    }
    println!("== reinit after move");
    {
        let mut o = Some(N("first"));
        let moved = o;
        o = Some(N("second"));
        println!("moved {} now {}", moved.is_some(), o.is_some());
    }
    println!("== done");
}
