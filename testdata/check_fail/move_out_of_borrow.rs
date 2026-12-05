//~ E0507
struct Person {
    name: String,
    age: u32,
}

impl Person {
    fn take_name(&self) -> String {
        self.name // E0507
    }
    fn age(&self) -> u32 {
        self.age // fine: Copy
    }
}

fn main() {
    let p = Person { name: "a".to_string(), age: 3 };
    let r = &p;
    let s = r.name; // E0507
    let v = vec!["x".to_string()];
    let first = v[0]; // E0507
    let n = &5;
    let k = *n; // fine: Copy
    let Person { age, .. } = *r; // fine: binds only a Copy field
    let owned = p.name; // fine: partial move of an owned local
    println!("{} {} {} {} {}", s, first, k, age, owned);
}
