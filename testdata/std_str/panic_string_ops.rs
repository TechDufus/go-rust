fn main() {
    let mut s = String::from("héllo");
    s.insert(1, 'x');
    println!("{}", s);
    s.truncate(5);
    println!("{}", s);
    s.remove(0);
    println!("{}", s);
    // index 1 is inside 'é'? no: after removal "xéllo"; 2 is inside é
    s.insert(2, 'y');
    println!("unreachable {}", s);
}
