// `&mut str` views of a String change its bytes in place: as_deref_mut on an
// Option<String>, `&mut s[a..b]`, as_mut_str, and a `&mut [u8]` slice.
fn shout(s: &mut str) {
    s.make_ascii_uppercase();
}

fn main() {
    let mut o = Some(String::from("hello"));
    if let Some(s) = o.as_deref_mut() {
        s.make_ascii_uppercase();
    }
    println!("{:?}", o);
    let mut t = String::from("abc");
    shout(&mut t);
    shout(&mut t[1..]);
    println!("{}", t);
    let mut u = String::from("MiXeD");
    u.as_mut_str().make_ascii_lowercase();
    println!("{}", u);
    let mut b = *b"aBcd";
    b[..2].make_ascii_uppercase();
    b[2..].make_ascii_lowercase();
    println!("{:?}", std::str::from_utf8(&b).unwrap());
}
