//~ E0658
fn f(_a: u8, _b: u8) {}
fn g<T>() where for<U> U: Clone {}
fn main() {
    #[allow(unused)]
    let a = 1;
    #[allow(unused)]
    f(1, 2);
    f(#[cfg(all())] 1, 2);
    let _v = [#[allow(unused)] 1, 2];
    let _t = (#[allow(unused)] 1, 2);
    let _x = #[allow(unused)] a + 1;
    let _m = match a { #[allow(unused)] _ => 0 };
    let _s = S { #[allow(unused)] x: 1 };
    let _c = #[allow(unused)] || 1;
    {
        #[allow(unused)]
        a
    };
}
struct S { x: u8 }
