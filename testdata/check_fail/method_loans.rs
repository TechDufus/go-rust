//~ E0502 E0505
use std::cell::RefCell;
use std::collections::HashMap;

struct Bag {
    items: Vec<i32>,
}
impl Bag {
    fn top(&self) -> &i32 {
        &self.items[0]
    }
    fn top_mut(&mut self) -> &mut i32 {
        &mut self.items[0]
    }
    fn count(&self) -> usize {
        self.items.len()
    }
    fn label<'a>(&self, s: &'a str) -> &'a str {
        s
    }
}

fn main() {
    let mut v = vec![1, 2];
    let f = v.first();
    v.push(3); // E0502
    println!("{:?}", f);

    let mut m: HashMap<i32, i32> = HashMap::new();
    let g = m.get(&1);
    m.insert(1, 2); // E0502
    println!("{:?}", g);

    let mut b = Bag { items: vec![1] };
    let t = b.top();
    b.items.push(2); // E0502
    println!("{}", t);

    let tm = b.top_mut();
    let n = b.count(); // E0502
    *tm += 1;
    println!("{}", n);

    let word = String::from("w");
    let l = b.label(&word);
    b.items.clear(); // fine: l borrows word, not b
    println!("{}", l);

    let c = RefCell::new(1);
    let r = c.borrow();
    drop(c); // E0505
    println!("{}", r);

    let mut s = String::from(" hi ");
    let tr = s.trim();
    println!("{}", tr);
    s.push('x'); // fine: tr is dead
    let it = v.iter();
    let total: i32 = it.sum();
    v.push(total); // fine
}
