// sort_unstable on user Ord structs and tuples (libc build.rs).
#[derive(Debug, PartialEq, Eq, PartialOrd, Ord, Clone)]
struct Cfg {
    name: &'static str,
    val: Option<u8>,
}

fn main() {
    let mut v = vec![
        Cfg { name: "b", val: None },
        Cfg { name: "a", val: Some(2) },
        Cfg { name: "a", val: Some(1) },
    ];
    v.sort_unstable();
    println!("{:?}", v);
    v.dedup();
    let mut w = vec![(3, 'c'), (1, 'z'), (1, 'a')];
    w.sort_unstable();
    println!("{:?} {}", w, v.len());
}
