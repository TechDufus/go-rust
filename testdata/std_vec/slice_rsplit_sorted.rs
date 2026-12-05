fn main() {
    let a = [1, 0, 2, 3, 0, 4];
    for p in a.rsplit(|x| *x == 0) {
        println!("{:?}", p);
    }
    let v = vec![1, 2, 2, 5];
    println!("{} {}", v.is_sorted_by(|a, b| a <= b), v.is_sorted_by_key(|x| -x));
    let mut w: Vec<i32> = Vec::new();
    println!("{:?}", w.try_reserve(10));
    w.push(1);
    println!("{:?}", [0u8; 0].rsplit(|_| true).count());
}
