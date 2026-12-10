// A user `Index<StateID>` picked for an associated-const index
// (`self.states[StateID::ZERO]`, regex-automata LiteralTrie).
use std::ops::Index;

#[derive(Clone, Copy, Debug)]
struct StateID(u32);

impl StateID {
    const ZERO: StateID = StateID(0);
    const LAST: StateID = StateID(2);
}

impl<T> Index<StateID> for Vec<T> {
    type Output = T;
    fn index(&self, i: StateID) -> &T {
        &self[i.0 as usize]
    }
}

struct Trie {
    states: Vec<&'static str>,
}

impl Trie {
    fn ends(&self) -> (&str, &str) {
        (self.states[StateID::ZERO], self.states[StateID::LAST])
    }
}

fn main() {
    let t = Trie { states: vec!["a", "b", "c"] };
    println!("{:?} {}", t.ends(), t.states[StateID::ZERO]);
}
