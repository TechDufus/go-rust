// `Vec::clone(&rc)` / `String::clone(&rc)` / `Vec::len(&boxed)`: a path call
// on a named type derefs its argument through references and smart pointers
// to that type (proc-macro2 RcVec::make_owned), it does not clone the Rc.
use std::mem;
use std::rc::Rc;

fn main() {
    let rc = Rc::new(vec![1, 2]);
    let v: Vec<i32> = Vec::clone(&rc);
    let s = Rc::new(String::from("x"));
    let t = String::clone(&s);
    let b = Box::new(vec![3]);
    let w = Vec::clone(&b);
    println!("{:?} {} {:?} {} {}", v, t, w, Vec::len(&rc), Rc::strong_count(&rc));

    let keep = Rc::new(vec![1, 2]);
    let mut shared = Rc::clone(&keep);
    let got = if let Some(owned) = Rc::get_mut(&mut shared) {
        mem::take(owned)
    } else {
        Vec::clone(&shared)
    };
    let again = Vec::clone(&shared);
    let total: i32 = got.into_iter().chain(again).sum();
    println!("{} {} {:?}", total, Rc::strong_count(&keep), keep);
}
