//~ E0382
struct S;
impl S {
    fn eat(self) {}
    fn look(&self) {}
}
fn main() {
    let a = S;
    a.eat();
    a.look();
    let o = Some(String::new());
    let _m = o.map(|s| s.len());
    let _o2 = o;
    let v = vec![1];
    let _i = v.into_iter();
    let _v2 = v;
    let st = String::from("x");
    let _b = st.into_bytes();
    let _s2 = st;
    let mut n = 0;
    let inc = || n += 1;
    let i1 = inc;
    let i2 = inc;
    let _ = (i1, i2);
    // fine: Copy receivers and non-consuming methods leave the value usable;
    // closures that only read their captures are Copy
    let r = Some(3);
    let _r1 = r.map(|x| x + 1);
    let _r2 = r;
    let q = vec![1u8];
    let _ = q.len();
    let _ = q;
    let k = 5;
    let read = || k + 1;
    let r1 = read;
    let r2 = read;
    let _ = (r1(), r2());
}
