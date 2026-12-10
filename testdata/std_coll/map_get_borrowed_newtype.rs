// HashMap<State, _> looked up by `&[u8]` through `impl Borrow<[u8]> for State`
// (regex-automata hybrid add_builder_state); get and get_mut.
use std::borrow::Borrow;
use std::collections::HashMap;
use std::sync::Arc;

#[derive(Clone, Debug, PartialEq, Eq, Hash)]
struct State(Arc<[u8]>);

impl Borrow<[u8]> for State {
    fn borrow(&self) -> &[u8] {
        &self.0
    }
}

struct Builder {
    repr: Vec<u8>,
}

impl Builder {
    fn as_bytes(&self) -> &[u8] {
        &self.repr
    }
}

fn main() {
    let mut m: HashMap<State, u32> = HashMap::new();
    m.insert(State(Arc::from(&b"ab"[..])), 7);
    m.insert(State(Arc::from(vec![1u8, 2, 3])), 9);
    let b = Builder { repr: b"ab".to_vec() };
    if let Some(&id) = m.get(b.as_bytes()) {
        println!("cached {}", id);
    }
    println!("{:?} {:?}", m.get(&[1u8, 2, 3][..]), m.get(&b"zz"[..]));
    if let Some(v) = m.get_mut(b.as_bytes()) {
        *v += 1;
    }
    println!("{:?}", m.get(b.as_bytes()));
}
