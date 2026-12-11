// `(a..b).chain(c..d)` on std ranges yields the first range then the second
// (strsim damerau_levenshtein builds its row this way).
fn main() {
    let max_val: isize = 5;
    let size = 4usize;
    let r: Vec<isize> = (max_val..max_val + 1).chain(0..(size - 1) as isize).collect();
    println!("{:?}", r);
    let s: Vec<u8> = (1..3u8).chain(7..=9).chain(20..21).collect();
    println!("{:?}", s);
    let n: i32 = (0..3).chain(10..12).sum();
    println!("{}", n);
}
