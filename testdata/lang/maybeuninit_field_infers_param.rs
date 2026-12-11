// A generic struct literal infers T through a `MaybeUninit<T>` field
// (`Node { data: MaybeUninit::new(t), next: Atomic::null() }`), so the next
// field is typed Atomic<Node<T>>, not the enclosing impl's T.
use std::marker::PhantomData;

struct Atomic<T> {
    p: usize,
    _m: PhantomData<*mut T>,
}

impl<T> Atomic<T> {
    fn null() -> Atomic<T> {
        Atomic { p: 0, _m: PhantomData }
    }
    fn is_null(&self) -> bool {
        self.p == 0
    }
}

struct Node<T> {
    data: std::mem::MaybeUninit<T>,
    next: Atomic<Node<T>>,
}

struct Owned<T> {
    b: Box<T>,
}

impl<T> Owned<T> {
    fn new(init: T) -> Owned<T> {
        Owned { b: Box::new(init) }
    }
}

struct Queue<T> {
    head: Atomic<Node<T>>,
    n: usize,
}

impl<T: std::fmt::Debug + Copy> Queue<T> {
    fn push(&mut self, t: T) -> bool {
        self.n += 1;
        let new = Owned::new(Node { data: std::mem::MaybeUninit::new(t), next: Atomic::null() });
        let ok = new.b.next.is_null();
        println!("{:?}", unsafe { new.b.data.assume_init() });
        ok
    }
}

fn main() {
    let mut q: Queue<u8> = Queue { head: Atomic::null(), n: 0 };
    let n = q.push(7);
    println!("{} {} {}", n, q.head.is_null(), q.n);
}
