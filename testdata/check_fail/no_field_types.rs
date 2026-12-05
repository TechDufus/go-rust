//~ E0609 E0615
// Fields on raw pointers (not auto-dereferenced), str, arrays and slices.
struct P { x: u8 }
fn main() {
    let p = P { x: 1 };
    let rp: *const P = &p;
    let _ = rp.x;
    let s: &str = "a";
    let _ = s.len;
    let _ = s.desc;
    let arr = [1, 2];
    let _ = arr.0;
    let sl: &[u8] = &[1];
    let _ = sl.first;
    // fine: dereferenced pointers, tuple fields, methods called
    let t = (1u8,);
    let _ = t.0;
    let _ = s.len();
    unsafe { let _ = (*rp).x; }
}
