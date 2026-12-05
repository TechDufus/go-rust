use std::cell::{Cell, OnceCell, RefCell};
use std::collections::HashMap;
use std::rc::Rc;
use std::sync::Arc;

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord, Hash)]
struct P {
    x: i32,
    y: i32,
}

fn main() {
    let mut a = Rc::new(vec![1, 2, 3]);
    println!("{:?}", Rc::get_mut(&mut a).map(|v| v.len()));
    let b = Rc::clone(&a);
    println!("{:?}", Rc::get_mut(&mut a).is_none());
    Rc::make_mut(&mut a).push(4);
    println!("{:?} {:?}", a, b);
    println!("{} {}", Rc::strong_count(&a), Rc::strong_count(&b));
    println!("{}", Rc::ptr_eq(&a, &b));
    println!("{:?}", Rc::try_unwrap(a));
    let c = Rc::clone(&b);
    println!("{:?}", Rc::try_unwrap(b));
    println!("{:?}", Rc::into_inner(c));

    let x = Rc::new(P { x: 1, y: 2 });
    let y = Rc::new(P { x: 1, y: 2 });
    println!("{} {} {}", x == y, Rc::ptr_eq(&x, &y), x < Rc::new(P { x: 1, y: 3 }));
    println!("{:?} {}", x, x.x + x.y);
    println!("{:#?}", x);
    let mut m: HashMap<Rc<P>, &str> = HashMap::new();
    m.insert(Rc::clone(&x), "found");
    println!("{:?}", m.get(&y));
    println!("{:>8}|{:<5}|{:^7}|", Rc::new(42), Rc::new(7), Rc::new("mid"));
    println!("{}", Rc::new(2.5) );

    let arc = Arc::new(5);
    let arc2 = arc.clone();
    println!("{} {}", Arc::strong_count(&arc), *arc2 + 1);
    println!("{:?}", Arc::try_unwrap(arc).is_err());
    println!("{:?}", Arc::try_unwrap(arc2));

    let r = Rc::new(RefCell::new(5));
    println!("{}", r.replace(6));
    println!("{}", r.replace_with(|v| *v * 2));
    println!("{:?}", r);
    let other = RefCell::new(100);
    r.swap(&other);
    println!("{} {}", r.borrow(), other.borrow());
    println!("{}", r.take());
    println!("{:?}", r);
    let mut owned = RefCell::new(vec![1]);
    owned.get_mut().push(2);
    println!("{:?}", owned.into_inner());

    let cell = Cell::new(3);
    cell.set(cell.get() + 1);
    println!("{} {}", cell.replace(10), cell.get());
    println!("{} {:?}", cell.take(), cell);
    let c1 = Cell::new(1);
    let c2 = Cell::new(2);
    c1.swap(&c2);
    println!("{} {}", c1.get(), c2.get());
    println!("{}", c1.into_inner());

    let once: OnceCell<i32> = OnceCell::new();
    println!("{:?}", once.get());
    println!("{}", once.get_or_init(|| 5));
    println!("{:?} {:?}", once.set(6), once.get());
    println!("{:?}", once);

    let b = RefCell::new(1);
    {
        let g1 = b.borrow();
        let g2 = b.borrow();
        println!("{} {} {:?}", *g1, *g2, b.try_borrow_mut().is_err());
        println!("{:?}", b);
    }
    {
        let mut g = b.borrow_mut();
        *g += 1;
        println!("{:?} {:?}", b.try_borrow().is_err(), b.try_borrow_mut().is_err());
        println!("{:?}", b);
    }
    println!("{:?}", b.try_borrow().map(|v| *v));
    let held = b.borrow_mut();
    println!("{}", b.try_borrow().unwrap_err());
    drop(held);
    let held = b.borrow();
    println!("{}", b.try_borrow_mut().unwrap_err());
    println!("{:?}", b.try_borrow_mut().unwrap_err());
    drop(held);
}
