use std::collections::HashMap;

fn main() {
    let mut m: HashMap<&str, i32> = HashMap::new();
    m.insert("a", 1);
    println!("{}", m["a"]);
    println!("before");
    let v = m["missing"];
    println!("unreachable {}", v);
}
