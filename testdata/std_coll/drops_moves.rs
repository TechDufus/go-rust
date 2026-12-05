use std::collections::{BTreeMap, VecDeque};

struct Noisy(&'static str);

impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

struct Holder {
    items: VecDeque<Noisy>,
    named: BTreeMap<u8, Noisy>,
}

fn build() -> VecDeque<Noisy> {
    let mut q = VecDeque::new();
    q.push_back(Noisy("q1"));
    q.push_back(Noisy("q2"));
    q
}

fn consume(q: VecDeque<Noisy>) -> usize {
    println!("consuming");
    q.len()
}

fn main() {
    let q = build();
    println!("built {}", q.len());
    let n = consume(q);
    println!("consumed {}", n);

    let mut h = Holder { items: VecDeque::new(), named: BTreeMap::new() };
    h.items.push_back(Noisy("h1"));
    h.named.insert(2, Noisy("n2"));
    h.named.insert(1, Noisy("n1"));
    println!("holder ready");
    {
        let taken: VecDeque<Noisy> = h.items.drain(..).collect();
        println!("taken {}", taken.len());
    }
    println!("after scope");
    let first = h.named.pop_first();
    println!("popped {}", first.is_some());
    println!("end of main");
}
