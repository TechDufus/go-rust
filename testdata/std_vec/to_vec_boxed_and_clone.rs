// to_vec on Box<[T]> (through a pattern `ref` and a `&Box<[T]>`), and on
// slices/arrays of owned elements: each element is cloned, the source kept.
struct Lit(Box<[u8]>);

enum Kind {
    Empty,
    L(Lit),
}

fn bytes_of(k: &Kind) -> Vec<u8> {
    match *k {
        Kind::Empty => vec![],
        Kind::L(Lit(ref bytes)) => bytes.to_vec(),
    }
}

fn main() {
    let k = Kind::L(Lit(vec![1u8, 2, 3].into_boxed_slice()));
    println!("{:?} {:?}", bytes_of(&k), bytes_of(&Kind::Empty));
    let b: Box<[u8]> = Box::new([4, 5]);
    let v = b.to_vec();
    let r = &b;
    println!("{:?} {:?} {} {}", v, r.to_vec(), r.len(), b[1]);
    let s: Box<[String]> = vec!["a".to_string()].into_boxed_slice();
    let mut t = s.to_vec();
    t[0].push('!');
    println!("{:?} {:?}", s, t);
    let ds = [D(1), D(2)];
    let dv = ds.to_vec();
    println!("{} {}", dv.len(), ds.len());
}

#[derive(Clone)]
struct D(u8);
impl Drop for D {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}
