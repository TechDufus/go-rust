// A tuple struct whose field is a std `UnsafeCell<T>` infers T from the
// constructor argument (no annotation on the binding).
struct Cell<T>(std::cell::UnsafeCell<T>);

impl<T> Cell<T> {
    fn with_mut<R>(&self, f: impl FnOnce(*mut T) -> R) -> R {
        f(self.0.get())
    }
}

struct Bag {
    items: Vec<u32>,
}

fn main() {
    let c = Cell(std::cell::UnsafeCell::new(Bag { items: vec![1] }));
    let bag = c.with_mut(|b| unsafe { &mut *b });
    bag.items.push(2);
    let n = c.with_mut(|b| unsafe { (*b).items.len() });
    println!("{}", n);
}
