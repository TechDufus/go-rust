// E0631: type mismatch in closure and function arguments passed to `Fn`,
// `FnMut`, `FnOnce`, or `AsyncFn` bounds (generic calls, std methods like
// `Iterator::map`, `Option::and_then`, `Vec::sort_by`, tuple-variant
// constructors, and conflicting multiple `Fn` bounds), plus valid look-alikes.
#![allow(dead_code, unused_variables)]

enum Sexpr<'a, S> {
    Ident(&'a mut S),
}

enum Tok<'a> {
    Word(&'a str),
}

fn takes_imm(_x: &isize) {}
fn takes_mut(_x: &mut isize) {}
fn takes_str(_s: &str) -> Option<()> {
    Some(())
}
fn takes_string(_s: String) -> Option<()> {
    Some(())
}
fn generic<T>(_: T) -> Option<()> {
    Some(())
}
fn generic_ref<T>(_: &T) -> Option<()> {
    Some(())
}

fn apply<T, F: FnOnce(T)>(t: T, f: F) {
    f(t)
}
fn map_ref<Foo, T, F: FnOnce(&Foo) -> T>(_f: F) {}
fn map_str<'a, F: Fn(String) -> Tok<'a>>(_f: F) {}
fn takes_async(_: impl AsyncFn(&mut i32)) {}
fn multi_fn<F: Fn(&char) -> bool + Fn(char) -> bool>(_f: F) {}

fn main() {
    // Inline closure argument mismatches
    let a = [(1u32, 2u32)];
    let _ = a.iter().map(|_: (u32, u32)| 45);
    let _ = a.iter().map(|_: &(u16, u16)| 45);
    let _ = a.iter().map(|_: &(u32, u32)| 45);

    // Local closure passed to Vec::sort_by
    let mut v = vec![(1,)];
    let bad_cmp = |(x,), (y,)| std::cmp::Ordering::Equal;
    v.sort_by(bad_cmp);
    let ok_cmp = |&(x,), &(y,)| std::cmp::Ordering::Equal;
    v.sort_by(ok_cmp);

    // Function items with mismatched mutability
    apply(&3, takes_imm);
    apply(&3, takes_mut);
    apply(&mut 3, takes_mut);
    apply(&mut 3, takes_imm);

    // Option::and_then with function items
    let s = Some(String::new());
    let _: Option<()> = s.clone().and_then(takes_str);
    let _: Option<()> = s.clone().and_then(generic_ref);
    let _: Option<()> = s.clone().and_then(takes_string);
    let _: Option<()> = s.and_then(generic);

    // Tuple variant constructors
    map_ref(Sexpr::Ident);
    map_str(Tok::Word);

    // AsyncFn bound
    takes_async(|_: i32| async {});
    takes_async(|_: &mut i32| async {});

    // Conflicting multiple Fn bounds
    let flag = true;
    multi_fn(move |_x| flag);
}
