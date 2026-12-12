// Inclusive ranges ending at the type's MAX collect, loop and sum without
// stepping past the end; `sum::<u32>()` over mapped u8 items sums in u32.
fn main() {
    let all: Vec<u8> = (0u8..=255).collect();
    println!("{} {:?}", all.len(), all.last());
    let mut n = 0u32;
    for b in 250u8..=255 {
        n += b as u32;
    }
    println!("{}", n);
    let v: Vec<i8> = (120i8..=127).rev().collect();
    println!("{:?}", v);
    println!("{}", (0u8..=255).map(|x| x as u32).sum::<u32>());
}
