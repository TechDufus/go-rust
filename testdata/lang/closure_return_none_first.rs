// A move closure whose first return is `return None;` then `Some(x)`: the
// Option element type comes from the later value.
fn main() {
    let v = vec![1u32, 2];
    let mut i = 0;
    let mut f = move || {
        if i == 2 {
            return None;
        }
        let x = v[i];
        i += 1;
        Some(x)
    };
    println!("{:?} {:?} {:?}", f(), f(), f());
}
