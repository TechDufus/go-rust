// Pretty Debug ({:#?}) of derived and std types, and the Formatter Debug
// builders (debug_struct/tuple/list/set/map, entries, finish_non_exhaustive)
// with the # flag flowing into nested values and delegating impls.
use std::fmt;

#[derive(Debug, Clone)]
struct Point {
    x: i32,
    y: i32,
}

#[derive(Debug)]
enum Shape {
    Empty,
    Circle(Point, u32),
    Poly { pts: Vec<Point>, closed: bool },
}

#[derive(Debug)]
struct Unit;

#[derive(Debug)]
struct Wrap(Option<(i32, &'static str)>);

struct Secret {
    id: u32,
    tags: Vec<&'static str>,
}
impl fmt::Debug for Secret {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.debug_struct("Secret").field("id", &self.id).field("tags", &self.tags).finish_non_exhaustive()
    }
}

struct Pairs(Vec<(&'static str, i32)>);
impl fmt::Debug for Pairs {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.debug_map().entries(self.0.iter().map(|(k, v)| (k, v))).finish()
    }
}

struct Bag(Vec<u8>);
impl fmt::Debug for Bag {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let mut s = f.debug_set();
        for b in &self.0 {
            s.entry(b);
        }
        s.finish()
    }
}

struct Seq(Vec<i32>);
impl fmt::Debug for Seq {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.debug_list().entries(self.0.iter()).entry(&"end").finish()
    }
}

struct Tup(i32, Point);
impl fmt::Debug for Tup {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.debug_tuple("Tup").field(&self.0).field(&self.1).finish()
    }
}

struct Flag;
impl fmt::Debug for Flag {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        if f.alternate() {
            f.write_str("Flag(alt)")
        } else {
            f.write_str("Flag")
        }
    }
}

struct Plain(Point);
impl fmt::Debug for Plain {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        // write! starts a fresh spec: no # flag inside.
        write!(f, "Plain[{:?}]", self.0)
    }
}

struct Empty;
impl fmt::Debug for Empty {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.debug_struct("Empty").finish()?;
        f.debug_tuple("").finish()?;
        f.debug_list().finish()?;
        f.debug_struct("E2").finish_non_exhaustive()
    }
}

fn main() {
    let p = Point { x: 1, y: -2 };
    let shapes = vec![
        Shape::Empty,
        Shape::Circle(p.clone(), 3),
        Shape::Poly { pts: vec![p.clone(), Point { x: 0, y: 0 }], closed: true },
        Shape::Poly { pts: vec![], closed: false },
    ];
    println!("{:?}", shapes);
    println!("{:#?}", shapes);
    println!("{:#?}", (1, "a"));
    println!("{:#?} {:#?}", (5,), Unit);
    println!("{:#?}", Wrap(Some((7, "x\ny"))));
    let r: Result<Vec<i32>, String> = Ok(vec![1]);
    println!("{:#?}", r);
    println!("{:#?}", [[1, 2], [3, 4]]);
    let s = Secret { id: 9, tags: vec!["a", "b"] };
    println!("{:?}", s);
    println!("{:#?}", s);
    let m = Pairs(vec![("one", 1), ("two", 2)]);
    println!("{:?}", m);
    println!("{:#?}", m);
    println!("{:?} {:#?}", Bag(vec![3, 1]), Bag(vec![]));
    println!("{:?}", Seq(vec![4, 5]));
    println!("{:#?}", Seq(vec![4]));
    println!("{:?}", Tup(1, p.clone()));
    println!("{:#?}", Tup(1, p.clone()));
    println!("{:?} {:#?}", Flag, Flag);
    println!("{:#?}", vec![Flag]);
    println!("{:#?}", Plain(p.clone()));
    println!("{:?}", Empty);
    println!("{:#?}", Empty);
    println!("{:#?}", Some(Secret { id: 1, tags: vec![] }));
}
