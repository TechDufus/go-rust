// A `B: Into<Vec<u8>>` parameter (regex-syntax Literal::exact): an untyped
// vec![] / Vec::new() argument is a Vec<u8>; &str and String convert to bytes.
#[derive(Debug)]
struct Literal {
    bytes: Vec<u8>,
    exact: bool,
}

impl Literal {
    fn exact<B: Into<Vec<u8>>>(bytes: B) -> Literal {
        Literal { bytes: bytes.into(), exact: true }
    }
}

fn wrap<T: Into<Vec<u16>>>(t: T) -> usize {
    let v: Vec<u16> = t.into();
    v.len()
}

fn main() {
    let a = Literal::exact(vec![]);
    let b = Literal::exact(Vec::new());
    let c = Literal::exact("ab");
    let mut d = Literal::exact(vec![b'x']);
    d.bytes.push(b'y');
    println!("{:?} {:?} {:?} {:?}", a, b, c, d);
    println!("{} {}", wrap(vec![]), wrap(vec![1u16, 2]));
    println!("{:?}", Literal::exact(String::from("hé")));
}
