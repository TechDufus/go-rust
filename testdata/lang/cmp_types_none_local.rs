// `let mut prev = None;` first used in `prev != Some(class)`: the comparison
// types the local (aho-corasick sparse_iter).
struct Classes([u8; 4]);

impl Classes {
    fn get(&self, b: u8) -> u8 {
        self.0[b as usize % 4]
    }
}

fn sparse<F: FnMut(u8, u8)>(classes: &Classes, mut f: F) {
    let mut prev_class = None;
    for b in 0..=7u8 {
        let class = classes.get(b);
        if prev_class != Some(class) {
            f(b, class);
            prev_class = Some(class);
        }
    }
}

fn main() {
    let c = Classes([0, 0, 1, 1]);
    sparse(&c, |b, class| print!("{}:{} ", b, class));
    println!();
    let mut last = None;
    let mut runs = 0;
    for w in [3u64, 3, 9, 9, 3] {
        if last != Some(w) {
            runs += 1;
        }
        last = Some(w);
    }
    println!("{} {:?}", runs, last);
}
