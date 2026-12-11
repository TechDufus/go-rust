// `let b: Box<[Slot<T>]> = (0..n).map(|i| Slot { .., value:
// UnsafeCell::new(MaybeUninit::uninit()) }).collect()`: the boxed slice's
// element types the map closure's struct literal (crossbeam-queue ArrayQueue).
use std::cell::UnsafeCell;
use std::mem::MaybeUninit;

struct Slot<T> {
    stamp: usize,
    value: UnsafeCell<MaybeUninit<T>>,
}

struct Queue<T> {
    buffer: Box<[Slot<T>]>,
}

impl<T> Queue<T> {
    fn new(cap: usize) -> Queue<T> {
        let buffer: Box<[Slot<T>]> = (0..cap)
            .map(|i| Slot { stamp: i, value: UnsafeCell::new(MaybeUninit::uninit()) })
            .collect();
        Queue { buffer }
    }
    fn put(&self, i: usize, v: T) {
        unsafe { (*self.buffer[i].value.get()).write(v) };
    }
    fn get(&self, i: usize) -> &T {
        unsafe { (*self.buffer[i].value.get()).assume_init_ref() }
    }
}

fn main() {
    let q: Queue<[u64; 4]> = Queue::new(3);
    q.put(1, [1, 2, 3, 4]);
    q.put(2, [5, 6, 7, 8]);
    println!("{:?} {:?} {}", q.get(1), q.get(2), q.buffer[2].stamp);
    let v: Vec<(usize, Option<String>)> = (0..2).map(|i| (i, None)).collect();
    println!("{:?}", v);
}
