// Methods and fields reached through a scope guard's Deref/DerefMut, with the
// drop closure typed as a closure and as a returned `impl FnMut(&mut T)`
// (hashbrown's ScopeGuard shape, where-clause bounds included).
mod closure_guard {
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

    struct Inner {
        slots: Vec<u32>,
    }

    impl Inner {
        fn find_slot(&self, want: u32) -> Option<usize> {
            self.slots.iter().position(|&s| s == want)
        }
        fn insert_at(&mut self, i: usize, v: u32) {
            self.slots[i] = v;
        }
    }

    fn resize(n: usize) -> Vec<u32> {
        let mut g = Guard {
            value: Inner { slots: vec![0; n] },
            on_drop: |t: &mut Inner| println!("dropping {}", t.slots.len()),
        };
        let i = g.find_slot(0).unwrap();
        g.insert_at(i, 7);
        let j = g.find_slot(0).unwrap();
        g.insert_at(j, 9);
        g.slots.clone()
    }

    pub fn run() {
        println!("{:?}", resize(3));
    }
}

mod impl_fnmut_guard {
    use std::ops::{Deref, DerefMut};

    struct ScopeGuard<T, F>
    where
        F: FnMut(&mut T),
    {
        dropfn: F,
        value: T,
    }

    fn guard<T, F>(value: T, dropfn: F) -> ScopeGuard<T, F>
    where
        F: FnMut(&mut T),
    {
        ScopeGuard { dropfn, value }
    }

    impl<T, F> Deref for ScopeGuard<T, F>
    where
        F: FnMut(&mut T),
    {
        type Target = T;
        fn deref(&self) -> &T {
            &self.value
        }
    }

    impl<T, F> DerefMut for ScopeGuard<T, F>
    where
        F: FnMut(&mut T),
    {
        fn deref_mut(&mut self) -> &mut T {
            &mut self.value
        }
    }

    impl<T, F> Drop for ScopeGuard<T, F>
    where
        F: FnMut(&mut T),
    {
        fn drop(&mut self) {
            (self.dropfn)(&mut self.value);
        }
    }

    struct Inner {
        slots: Vec<u32>,
    }

    impl Inner {
        fn prepare_resize<'a>(&self, n: usize, tag: &'a str) -> Result<ScopeGuard<Self, impl FnMut(&mut Self) + 'a>, String> {
            if n == 0 {
                return Err("zero".to_string());
            }
            Ok(guard(Inner { slots: vec![0; n] }, move |t| println!("{} {}", tag, t.slots.len())))
        }
        fn find_slot(&self, want: u32) -> Option<usize> {
            self.slots.iter().position(|&s| s == want)
        }
        fn insert_at(&mut self, i: usize, v: u32) {
            self.slots[i] = v;
        }
        fn resize(&mut self, n: usize) -> Result<(), String> {
            let mut new_table = self.prepare_resize(n, "guard")?;
            for &v in &self.slots {
                let i = new_table.find_slot(0).unwrap();
                new_table.insert_at(i, v);
            }
            std::mem::swap(&mut self.slots, &mut new_table.slots);
            Ok(())
        }
    }

    pub fn run() {
        let mut t = Inner { slots: vec![4, 5] };
        println!("{:?} {:?}", t.resize(3), t.slots);
        println!("{:?}", t.resize(0));
    }
}

fn main() {
    closure_guard::run();
    impl_fnmut_guard::run();
}
