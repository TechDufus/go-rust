// `r.clone()` with `r: &T` clones T when T: Clone (a reference to a
// non-Clone type, or `&&T`, copies the reference); the recursion shape keeps
// clones of a path vector that is later popped.
fn main_refs() {
    let mut s = vec![1, 2];
    let c = s.clone();
    s.pop();
    println!("{:?}", c);
    let mut s2 = vec![1, 2];
    let r2 = &s2;
    let c2: Vec<i32> = r2.clone();
    s2.pop();
    println!("{:?}", c2);
    let mut s3 = vec![1, 2];
    let r3 = &s3;
    let c3 = (*r3).clone();
    s3.pop();
    println!("{:?}", c3);
    let mut s4 = vec![1, 2];
    let r4 = &s4;
    let c4 = r4.clone();
    println!("{:?}", c4);
    s4.pop();
    println!("{:?}", c4);
    struct NoClone(u8);
    let n = NoClone(7);
    let rn = &n;
    let cn: &NoClone = rn.clone();
    println!("{}", cn.0);
    let s5 = vec![9];
    let r5 = &s5;
    let rr5 = &r5;
    let c5: &Vec<i32> = rr5.clone();
    println!("{:?} {}", c5, std::ptr::eq(c5, &s5));
    let s6 = String::from("hi");
    let r6 = &s6;
    let o6: String = r6.to_owned();
    println!("{} {}", o6, std::ptr::eq(o6.as_str(), s6.as_str()));
}
fn visit<F>(path: &mut Vec<String>, depth: u32, cb: &mut F)
where
    F: FnMut(&Vec<String>, u32),
{
    cb(path, depth);
    if depth < 2 {
        path.push(format!("k{}", depth));
        visit(path, depth + 1, cb);
        path.pop();
    }
}

fn show(p: &Vec<String>) -> Vec<String> {
    p.clone()
}

fn main_rec() {
    let mut path = Vec::new();
    let mut seen = Vec::new();
    visit(&mut path, 0, &mut |p, d| seen.push((d, p.clone(), show(p))));
    println!("{:?}", seen);
    let mut v = vec![String::from("x")];
    let r: &mut Vec<String> = &mut v;
    let f = |p: &Vec<String>| p.clone();
    r.push("y".into());
    println!("{:?}", f(r));
}
fn main() {
    main_refs();
    main_rec();
}
