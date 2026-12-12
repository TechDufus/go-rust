// A DFA built from an NFA shares its prefilter through
// `nfa.prefilter().cloned()`: the shared Arc<dyn ..> outlives the NFA.
use std::sync::Arc;

trait Finder: Send + Sync {
    fn find(&self, h: &[u8]) -> Option<usize>;
}

struct Byte(u8);
impl Finder for Byte {
    fn find(&self, h: &[u8]) -> Option<usize> {
        h.iter().position(|&b| b == self.0)
    }
}

#[derive(Clone)]
struct Prefilter {
    finder: Arc<dyn Finder>,
    mem: usize,
}

trait Automaton {
    fn prefilter(&self) -> Option<&Prefilter>;
}

struct Nfa {
    prefilter: Option<Prefilter>,
}

impl Automaton for Nfa {
    fn prefilter(&self) -> Option<&Prefilter> {
        self.prefilter.as_ref()
    }
}

struct Dfa {
    prefilter: Option<Prefilter>,
}

fn build(nfa: &Nfa) -> Dfa {
    Dfa { prefilter: nfa.prefilter().cloned() }
}

fn build2(nfa: &Nfa) -> Dfa {
    Dfa { prefilter: nfa.prefilter().map(|p| p.clone()) }
}

fn main() {
    let nfa = Nfa { prefilter: Some(Prefilter { finder: Arc::new(Byte(b'x')), mem: 3 }) };
    let dfa = build(&nfa);
    let dfa2 = build2(&nfa);
    println!("{}", Arc::strong_count(&nfa.prefilter.as_ref().unwrap().finder));
    drop(nfa);
    let p = dfa.prefilter.as_ref().unwrap();
    println!("{:?} {}", p.finder.find(b"abxd"), p.mem);
    let p2 = dfa2.prefilter.as_ref().unwrap();
    println!("{:?} {}", p2.finder.find(b"xx"), Arc::strong_count(&p2.finder));
}
