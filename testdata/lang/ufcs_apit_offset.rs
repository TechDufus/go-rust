// UFCS calls of methods with `impl Fn` parameters (`NFA::remap(self, map)`,
// aho-corasick Remappable): argument i+1 is parameter i.
#[derive(Debug)]
struct NFA {
    states: Vec<u32>,
}

impl NFA {
    fn remap(&mut self, map: impl Fn(u32) -> u32) {
        for s in self.states.iter_mut() {
            *s = map(*s);
        }
    }
    fn shift(&mut self, k: u32, f: impl Fn(u32, u32) -> u32) {
        for s in self.states.iter_mut() {
            *s = f(*s, k);
        }
    }
}

trait Remappable {
    fn remap(&mut self, map: impl Fn(u32) -> u32);
}

impl Remappable for NFA {
    fn remap(&mut self, map: impl Fn(u32) -> u32) {
        NFA::remap(self, map)
    }
}

fn go(r: &mut impl Remappable, add: u32) {
    r.remap(|id| id + add);
}

fn main() {
    let mut n = NFA { states: vec![1, 2, 3] };
    go(&mut n, 10);
    NFA::shift(&mut n, 2, |a, b| a * b);
    println!("{:?}", n);
}
