// Writes and mutable borrows through a user Deref type use DerefMut:
// `*n = 5`, `*n += 1`, `&mut *n`, `(*p).x = 9`, `p.x += 1`, `&mut w.x` and
// `(*v).push(..)`; reads (`*n`, `&*n`) use Deref.
mod counted {
    use std::cell::Cell;
    use std::ops::{Deref, DerefMut};

    struct Counted<T> {
        imm: Cell<usize>,
        muts: usize,
        value: T,
    }
    impl<T> Counted<T> {
        fn new(value: T) -> Self {
            Counted { imm: Cell::new(0), muts: 0, value }
        }
        fn counts(&self) -> (usize, usize) {
            (self.imm.get(), self.muts)
        }
    }
    impl<T> Deref for Counted<T> {
        type Target = T;
        fn deref(&self) -> &T {
            self.imm.set(self.imm.get() + 1);
            &self.value
        }
    }
    impl<T> DerefMut for Counted<T> {
        fn deref_mut(&mut self) -> &mut T {
            self.muts += 1;
            &mut self.value
        }
    }
    #[derive(Debug)]
    struct P {
        x: i32,
    }

    pub fn run() {
        let mut n = Counted::new(0);
        let _ = *n;
        println!("{:?}", n.counts());
        let _ = &*n;
        println!("{:?}", n.counts());
        let r = &mut *n;
        *r += 2;
        println!("{:?} {}", n.counts(), n.value);
        *n = 5;
        println!("{:?} {}", n.counts(), n.value);
        *n += 1;
        println!("{:?} {}", n.counts(), n.value);
        let mut v = Counted::new(Vec::new());
        *v = vec![1, 2];
        v.push(3);
        (*v).push(4);
        println!("{:?}", v.counts());
        println!("{:?} {:?}", v.counts(), v.value);
        let mut p = Counted::new(P { x: 1 });
        (*p).x = 9;
        println!("{:?}", p.counts());
        p.x += 1;
        println!("{:?} {:?}", p.counts(), p.value);
    }
}

mod field {
    use std::ops::{Deref, DerefMut};
    struct W(P);
    struct P {
        x: i32,
    }
    impl Deref for W {
        type Target = P;
        fn deref(&self) -> &P {
            println!("deref");
            &self.0
        }
    }
    impl DerefMut for W {
        fn deref_mut(&mut self) -> &mut P {
            println!("deref_mut");
            &mut self.0
        }
    }
    pub fn run() {
        let mut w = W(P { x: 1 });
        w.x += 1;
        w.x = 5;
        let r = &mut w.x;
        *r += 1;
        println!("{}", w.x);
    }
}

fn main() {
    counted::run();
    field::run();
}
