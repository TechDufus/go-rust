fn main() {
    let s = String::from("añb");
    println!("{}", &s[0..1]);
    println!("{}", &s[1..3]);
    let t = &s[0..2];
    println!("unreachable {}", t);
}
