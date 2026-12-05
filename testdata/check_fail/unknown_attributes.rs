//~ noncode:2
#[foo]
fn f() {}
#[derive(Default)]
enum E {
    #[default]
    A,
}
#[rustfmt::skip]
fn g() {}
#[cfg(any())]
#[nonexistent]
fn h() {}
fn main() {
    #[bar]
    let _x = 1;
}
