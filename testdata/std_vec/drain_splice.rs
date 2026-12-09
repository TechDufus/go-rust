// Vec::drain / Vec::splice (removed elements in order, replacement in place),
// drop timing of results a statement discards (`v.drain(..);`,
// `let _ = mem::replace(..)`), truncate/clear dropping what they remove,
// VecDeque::as_slices, and the trim_left/right_matches aliases.
use std::collections::VecDeque;
use std::mem;

struct N(u8);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    let mut v = vec![1u32, 2, 3, 4, 5, 6];
    let d: Vec<u32> = v.drain(1..3).collect();
    println!("{:?} {:?}", v, d);
    v.drain(..1);
    println!("{:?}", v);
    let removed: Vec<u32> = v.splice(1..2, [10, 11, 12]).collect();
    println!("{:?} {:?}", v, removed);
    v.splice(0..0, vec![7]);
    println!("{:?}", v);
    v.splice(2..=3, []);
    println!("{:?}", v);
    let all: Vec<u32> = v.drain(..).collect();
    println!("{:?} {:?} {}", v, all, v.is_empty());

    let mut s = vec![String::from("a"), String::from("b"), String::from("c")];
    let mid: Vec<String> = s.splice(1..2, vec![String::from("x"), String::from("y")]).collect();
    println!("{:?} {:?}", s, mid);

    let mut n = vec![N(1), N(2), N(3), N(4), N(5)];
    n.drain(1..2);
    println!("after drain stmt");
    let kept: Vec<N> = n.splice(0..1, vec![N(9)]).collect();
    println!("kept {}", kept.len());
    drop(kept);
    n.truncate(2);
    println!("truncated {}", n.len());
    let mut slot = N(20);
    let _ = mem::replace(&mut slot, N(21));
    println!("replaced");
    n.clear();
    println!("cleared {}", n.len());

    println!("[{}] [{}]", "xxhixx".trim_right_matches('x'), "xxhixx".trim_left_matches("xx"));

    let mut q: VecDeque<u8> = VecDeque::new();
    q.push_back(1);
    q.push_back(2);
    q.push_front(0);
    let (a, b) = q.as_slices();
    println!("{} {}", a.len() + b.len(), a.iter().chain(b.iter()).map(|x| *x as u32).sum::<u32>());
}
