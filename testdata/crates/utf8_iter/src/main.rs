use utf8_iter::Utf8CharsEx;

fn main() {
    let s: String = b"a\xffb\xe2\x82".chars().collect();
    println!("{:?}", s);
    let v: Vec<u32> = "héllo".as_bytes().chars().map(|c| c as u32).collect();
    println!("{:?}", v);
    let rev: String = b"abc\xce\xbb".chars().rev().collect();
    println!("{:?}", rev);
    let idx: Vec<(usize, char)> = b"x\xc3\xa9y".char_indices().collect();
    println!("{:?}", idx);
}
