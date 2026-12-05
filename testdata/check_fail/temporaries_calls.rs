//~ E0716
// Temporaries borrowed by call and method arguments whose result carries
// the borrow (a returned reference, or a named lifetime in the result type)
// and is used later or dropped by a Drop impl.
fn id<T>(x: T) -> T { x }
fn pass(x: &u8) -> &u8 { x }
fn pick<'a>(x: &'a u8, _y: &u8) -> &'a u8 { x }
struct Holder<'a> { r: &'a u8 }
fn hold<'a>(r: &'a u8) -> Holder<'a> { Holder { r } }
struct D<'a>(&'a u8);
impl<'a> Drop for D<'a> { fn drop(&mut self) {} }
fn dd<'a>(r: &'a u8) -> D<'a> { D(r) }
struct S;
impl S { fn get<'a>(&self, x: &'a u8) -> &'a u8 { x } }
fn main() {
    let a = pass(&id(1));
    let _ = a;
    let o = Some(3u8);
    let b = o.as_ref().unwrap_or(&id(5));
    let _ = b;
    let h = hold(&id(2));
    let _ = h.r;
    let _d = dd(&id(4));
    let c = pick(&id(6), &7);
    let _ = c;
    let s = S;
    let e = s.get(&id(8));
    let _ = e;
    // fine: not used later, extended, promoted, other argument, owned result
    let _f = pass(&id(1));
    let g = &id(1);
    let _ = g;
    let k = pass(&3);
    let _ = k;
    let l = pick(&7, &id(6));
    let _ = l;
    let m = id(&id(1)).clone();
    let _ = m;
    let n = Holder { r: &id(1) };
    let _ = n.r;
    let p = pass(&id(1));
    let p = 3;
    let _ = p;
}
