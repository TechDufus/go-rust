//~ E0308
fn apply<F: Fn(u8) -> u8>(f: F) -> u8 { f(1) }
fn each<F>(f: F) where F: FnMut(&str) { let mut f = f; f("x"); }
fn run(f: impl FnOnce() -> String) -> String { f() }
struct Foo;
fn main() {
    let _ = apply(|x| x + 1);
    let _ = apply(|x| { let s: String = x; 0 });
    let _ = apply(|_| "no");
    each(|s| { let n: u32 = s; });
    let _ = run(|| 5);
    let _ = run(|| String::new());
    let a = Foo;
    let _: *const u8 = &a;
    let b = 1u8;
    let _: *const u8 = &b;
    let _: *mut u8 = &b;
    let mut c = [1u8, 2];
    let _: *const [u8] = &c;
    let _: *mut u8 = &mut c[0];
}
