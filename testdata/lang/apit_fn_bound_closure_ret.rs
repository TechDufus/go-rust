// A generic R bound only by `f: impl FnOnce(*mut T) -> R` takes the
// closure's return type (crossbeam-epoch `self.bag.with_mut(|b| &mut *b)`).
struct Cell<T>(std::cell::UnsafeCell<T>);

impl<T> Cell<T> {
    fn new(v: T) -> Self {
        Cell(std::cell::UnsafeCell::new(v))
    }
    fn with<R>(&self, f: impl FnOnce(*const T) -> R) -> R {
        f(self.0.get())
    }
    fn with_mut<R>(&self, f: impl FnOnce(*mut T) -> R) -> R {
        f(self.0.get())
    }
}

struct Bag {
    items: Vec<u32>,
}

impl Bag {
    fn is_empty(&self) -> bool {
        self.items.is_empty()
    }
    fn push(&mut self, x: u32) {
        self.items.push(x);
    }
}

struct Local {
    bag: Cell<Bag>,
}

impl Local {
    fn add(&self, x: u32) {
        let bag = self.bag.with_mut(|b| unsafe { &mut *b });
        bag.push(x);
    }
    fn report(&self) -> usize {
        let n = self.bag.with(|b| unsafe { (*b).items.len() });
        let bag = self.bag.with_mut(|b| unsafe { &mut *b });
        if !bag.is_empty() {
            println!("bag has {}", n);
        }
        n
    }
}

fn main() {
    let l = Local { bag: Cell::new(Bag { items: Vec::new() }) };
    println!("{}", l.report());
    l.add(4);
    l.add(5);
    println!("{}", l.report());
}
