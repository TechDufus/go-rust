// `move` closures pushed into the Vec that is in scope when they are
// created own only what they mention: dropping the Vec drops each closure's
// captures once (no cycle through the Vec itself).
struct Noisy(u32);
impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    let mut fns: Vec<Box<dyn Fn(i32) -> i32>> = Vec::new();
    for k in 1..=3 {
        let n = Noisy(k);
        fns.push(Box::new(move |x| x * n.0 as i32));
    }
    let results: Vec<i32> = fns.iter().map(|f| f(10)).collect();
    println!("{:?}", results);
    let keep = Noisy(9);
    let g = move || keep.0 + fns.len() as u32;
    println!("{}", g());
    println!("end");
}
