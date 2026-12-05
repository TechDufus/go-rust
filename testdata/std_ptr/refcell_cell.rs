use std::cell::{Cell, OnceCell, RefCell};
use std::rc::Rc;

#[derive(Debug, Default)]
struct Counter {
    hits: Cell<u32>,
    log: RefCell<Vec<String>>,
}

impl Counter {
    fn hit(&self, who: &str) {
        self.hits.set(self.hits.get() + 1);
        self.log.borrow_mut().push(format!("{} hit", who));
    }
}

fn main() {
    let c = Cell::new(5);
    c.set(c.get() * 2);
    println!("{} {:?}", c.get(), c);
    let old = c.replace(1);
    println!("{} {}", old, c.get());
    let t = Cell::new("abc".to_string());
    let s = t.take();
    println!("{:?} {:?}", s, t.take());
    let (x, y) = (Cell::new(1), Cell::new(2));
    x.swap(&y);
    println!("{} {}", x.get(), y.get());
    println!("{}", x.into_inner());

    let r = RefCell::new(vec![1, 2, 3]);
    println!("{:?}", r);
    {
        let b1 = r.borrow();
        let b2 = r.borrow();
        println!("{} {} {}", b1.len(), b2[0], r.try_borrow().is_ok());
        println!("try_borrow_mut while shared: {:?}", r.try_borrow_mut().is_err());
        match r.try_borrow_mut() {
            Ok(_) => println!("unexpected"),
            Err(e) => println!("err: {} / {:?}", e, e),
        }
    }
    {
        let mut w = r.borrow_mut();
        w.push(4);
        println!("try_borrow while mut: {:?}", r.try_borrow().is_err());
        match r.try_borrow() {
            Ok(_) => println!("unexpected"),
            Err(e) => println!("err: {} / {:?}", e, e),
        }
        println!("{:?}", r);
    }
    println!("after: {:?}", r.borrow());
    println!("{:#?}", r);
    let prev = r.replace(vec![9]);
    println!("{:?} {:?}", prev, r.borrow());
    let taken = r.take();
    println!("{:?} {:?}", taken, r.borrow());
    let n = RefCell::new(10);
    let old = n.replace_with(|v| *v + 5);
    println!("{} {}", old, n.borrow());
    *n.borrow_mut() += 1;
    println!("{}", n.into_inner());

    let counter = Counter::default();
    counter.hit("a");
    counter.hit("b");
    println!("{:?}", counter);
    println!("{} {:?}", counter.hits.get(), counter.log.borrow());

    let shared = Rc::new(RefCell::new(0));
    let adders: Vec<Rc<RefCell<i32>>> = (0..3).map(|_| Rc::clone(&shared)).collect();
    for (i, a) in adders.iter().enumerate() {
        *a.borrow_mut() += i as i32 + 1;
    }
    println!("{} (strong {})", shared.borrow(), Rc::strong_count(&shared));
    drop(adders);
    println!("strong {}", Rc::strong_count(&shared));

    let once: OnceCell<String> = OnceCell::new();
    println!("{:?}", once.get());
    println!("{}", once.get_or_init(|| "init".to_string()));
    println!("{:?}", once.set("again".to_string()));
    println!("{:?}", once.get());

    let a = RefCell::new(1);
    let b = RefCell::new(2);
    a.swap(&b);
    println!("{:?} {:?} {}", a, b, a == b);
    let cell_eq = Cell::new(3) == Cell::new(3);
    println!("{}", cell_eq);
}
