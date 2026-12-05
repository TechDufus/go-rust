// str methods take a Pattern: char, &str, &String, &&str, char arrays and
// slices, or a FnMut(char) -> bool. An owned String, a number, a bool or a
// `&char` is E0277 at the argument. `clone()` of a std value has its type.
fn main() {
    let s = "hello";
    let o = String::from("he");
    let c = 'h';
    let _ = s.starts_with(o.clone());
    let _ = s.find(o.clone());
    let _ = s.strip_suffix(b'\n');
    let _ = s.contains(&c);
    let _ = s.split(1);
    let _ = s.replace(o.clone(), "x");
    let _ = s.splitn(2, o.clone());
    let _ = o.contains(true);
    let _ = s.contains("hi".to_string() + " you");
    // fine
    let _ = s.starts_with(&o);
    let _ = s.find(c);
    let _ = s.contains("x");
    let _ = s.split(['a', 'b']);
    let _ = s.split(&['a', 'b'][..]);
    let _ = s.matches(|c: char| c.is_alphabetic()).count();
    let _ = s.replace(&o, "x");
    let r: &&str = &"x";
    let _ = s.contains(r);
    let _ = s.splitn(2, ' ');
    let _ = o.trim_start_matches(char::is_numeric);
    let _: String = o.clone();
}
fn typed() {
    let o = String::new();
    let _: () = o.clone();
}
// a where clause makes `clone()` on `&mut T` clone the reference
fn cloneit(it: &mut ()) -> (&mut (), &mut ())
where
    for<'any> &'any mut (): Clone,
{
    (it.clone(), it)
}
// clone follows method probing: `&mut S` and `&S` clone S, `&&V` clones
// the inner reference
fn receivers(it: &mut String, r: &String, rr: &&Vec<u8>) {
    let _: () = it.clone();
    let _: () = r.clone();
    let _: () = rr.clone();
    // fine
    let _: &Vec<u8> = rr.clone();
    let _: String = it.clone();
}
