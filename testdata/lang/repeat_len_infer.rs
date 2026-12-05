fn takes(a: [i32; 4]) -> i32 {
    a.iter().sum()
}
fn three() -> [u8; 3] {
    let x: [u8; _] = [7; _];
    x
}
fn main() {
    println!("{}", takes([2; _]));
    let a: [u16; 2] = [9; _];
    println!("{:?} {:?}", a, three());
    println!("{}", [1u8; _] == [1, 1, 1]);
    println!("{}", [0; 2] == [0; _]);
    let b: [i64; _] = [5; 3];
    println!("{:?}", b);
}
