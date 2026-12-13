// iter::repeat_with(f).take(n).collect(): f called once per item taken
// (tokio's ShardedList), into a Vec of Mutexes, a Vec<u32>, and a String.
use std::cell::Cell;
use std::iter;
use std::sync::Mutex;

fn main() {
    let lists = iter::repeat_with(|| Mutex::new(Vec::<u8>::new()));
    let v: Vec<Mutex<Vec<u8>>> = lists.take(4).collect();
    v[2].lock().unwrap().push(9);
    println!("{} {:?}", v.len(), v.iter().map(|m| m.lock().unwrap().len()).collect::<Vec<_>>());
    let c = Cell::new(1u32);
    let pows: Vec<u32> = std::iter::repeat_with(|| {
        let x = c.get();
        c.set(x * 2);
        x
    })
    .take(6)
    .collect();
    println!("{:?}", pows);
    let mut n = 0;
    let s: String = iter::repeat_with(|| {
        n += 1;
        char::from(b'a' + n)
    })
    .take(3)
    .collect();
    println!("{} {}", s, n);
}
