fn main() {
    let names = vec![String::from("ferris"), String::from("gopher")];
    let first = &names[0];
    let moved = names;
    println!("{first} and {}", moved.len());
}
