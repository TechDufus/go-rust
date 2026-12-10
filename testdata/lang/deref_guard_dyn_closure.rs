// Field access through a user Deref whose target is itself a reference
// (`Guard<&mut Table>`), and a borrowed closure passed as `&dyn Fn(A, B) -> R`
// taking its parameter types from the trait object's signature.
mod guard_over_ref {
    use std::ops::{Deref, DerefMut};

    struct Guard<T, F: FnMut(&mut T)> {
        value: T,
        on_drop: F,
    }

    impl<T, F: FnMut(&mut T)> Deref for Guard<T, F> {
        type Target = T;
        fn deref(&self) -> &T {
            &self.value
        }
    }

    impl<T, F: FnMut(&mut T)> DerefMut for Guard<T, F> {
        fn deref_mut(&mut self) -> &mut T {
            &mut self.value
        }
    }

    impl<T, F: FnMut(&mut T)> Drop for Guard<T, F> {
        fn drop(&mut self) {
            (self.on_drop)(&mut self.value);
        }
    }

    struct Table {
        items: usize,
        name: String,
    }

    impl Table {
        fn clear(&mut self) {
            let g = Guard { value: self, on_drop: |t: &mut &mut Table| t.items = 0 };
            println!("{} {}", g.items, g.name);
        }
    }

    pub fn run() {
        let mut t = Table { items: 5, name: "t".to_string() };
        t.clear();
        println!("{}", t.items);
    }
}

mod dyn_fn_closure_hint {
    struct Inner {
        vals: Vec<u64>,
    }

    impl Inner {
        fn get(&self, i: usize) -> &u64 {
            &self.vals[i]
        }

        fn rehash(&mut self, hasher: &dyn Fn(&mut Self, usize) -> u64, drop: Option<fn(*mut u8)>) -> u64 {
            let mut s = 0;
            for i in 0..self.vals.len() {
                s += hasher(self, i);
            }
            s + drop.is_some() as u64
        }
    }

    fn compute(k: u64) -> u64 {
        let mut t = Inner { vals: vec![1, 2, 3] };
        t.rehash(&|table, index| *table.get(index) * k, None)
    }

    pub fn run() {
        println!("{}", compute(10));
    }
}

fn main() {
    guard_over_ref::run();
    dyn_fn_closure_hint::run();
}
