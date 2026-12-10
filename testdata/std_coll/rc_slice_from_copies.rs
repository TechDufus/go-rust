// Arc/Rc/Box::from(&slice) own a copy: later writes to the source buffer
// (regex-automata reusing its state builder) do not show through.
use std::rc::Rc;
use std::sync::Arc;

#[derive(Clone, Debug)]
struct State(Arc<[u8]>);

struct Builder {
    repr: Vec<u8>,
}

impl Builder {
    fn to_state(&self) -> State {
        State(Arc::from(&*self.repr))
    }
}

fn main() {
    let mut b = Builder { repr: vec![1, 2, 3] };
    let s1 = b.to_state();
    b.repr.clear();
    b.repr.extend_from_slice(&[9, 9, 9, 9]);
    let s2 = b.to_state();
    println!("{:?} {:?}", s1, s2);
    let mut v = vec![5u8, 6];
    let r: Rc<[u8]> = Rc::from(&v[..]);
    let a: Arc<[u8]> = Arc::from(&v[..]);
    v[0] = 0;
    let b2: Box<[u8]> = Box::from(&v[..]);
    v[1] = 0;
    println!("{:?} {:?} {:?} {:?}", r, a, b2, v);
}
