// Iterator::unzip of owned pairs (a Vec or a materialized chain) into two
// Vecs, and f32/f64::to_int_unchecked::<T>() (num-traits' float casts).
fn main() {
    let pairs = vec![(1, 'a'), (2, 'b'), (3, 'c')];
    let (nums, chars): (Vec<i32>, Vec<char>) = pairs.into_iter().unzip();
    println!("{:?} {:?}", nums, chars);
    let (a, b): (Vec<u8>, Vec<String>) = (0..4u8).map(|i| (i * 2, format!("x{}", i))).unzip();
    println!("{:?} {:?}", a, b);
    let f = 3.75f64;
    let i: i32 = unsafe { f.to_int_unchecked() };
    let j = unsafe { (-2.9f32).to_int_unchecked::<i64>() };
    let k = unsafe { 255.5f64.to_int_unchecked::<u8>() };
    println!("{} {} {}", i, j, k);
}
