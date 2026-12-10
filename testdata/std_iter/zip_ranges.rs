// `for` over zips with integer ranges on either side: bounded, inclusive,
// empty and reversed, unbounded (`10..`), negative starts, skip/take on the
// range, range with range, nested zips, and a range ending at the type's MAX.
mod shift_indices {
    struct Entry {
        hash: u64,
    }

    fn shift(entries: &[Entry], start: usize, end: usize) -> Vec<(usize, u64)> {
        let shifted = &entries[start..end];
        let mut out = Vec::new();
        for (i, entry) in (start..end).zip(shifted) {
            out.push((i, entry.hash));
        }
        out
    }

    pub fn run() {
        let e: Vec<Entry> = (0..5).map(|h| Entry { hash: h * 10 }).collect();
        println!("{:?}", shift(&e, 1, 4));
        let v = [7u8, 8, 9];
        for (a, b) in (10..).zip(&v) {
            print!("{}:{} ", a, b);
        }
        println!();
    }
}

mod edges {
    pub fn run() {
        let v = ['a', 'b', 'c', 'd'];
        for (i, c) in (1..=3).zip(&v) {
            print!("{}{} ", i, c);
        }
        println!();
        for (i, c) in (5..5).zip(&v) {
            print!("never {}{} ", i, c);
        }
        for (i, c) in (9..3).zip(&v) {
            print!("never {}{} ", i, c);
        }
        for (i, c) in (-2i8..).zip(v.iter()) {
            print!("{}{} ", i, c);
        }
        println!();
        for (i, c) in (0u64..10).skip(2).take(3).zip(&v) {
            print!("{}{} ", i, c);
        }
        println!();
        for (a, b) in (0..4).zip(100..) {
            print!("{}-{} ", a, b);
        }
        println!();
        for ((a, b), c) in (0..9).zip(&v).zip(20..22) {
            print!("{}{}{} ", a, b, c);
        }
        println!();
        for (i, x) in (250u8..=255).zip(0..10) {
            print!("{}:{} ", i, x);
        }
        println!();
    }
}

fn main() {
    shift_indices::run();
    edges::run();
}
