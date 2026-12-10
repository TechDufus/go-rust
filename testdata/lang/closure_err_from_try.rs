// `F: FnMut(&[u8]) -> Result<(), E>` with E fixed only by the `?` inside the
// closure (regex-automata RangeTrie::iter).
#[derive(Debug)]
struct BuildError(u32);

struct Trie {
    seqs: Vec<Vec<u8>>,
}

impl Trie {
    fn iter<E, F: FnMut(&[u8]) -> Result<(), E>>(&self, mut f: F) -> Result<(), E> {
        for s in self.seqs.iter() {
            f(s)?;
        }
        Ok(())
    }
}

struct Comp {
    total: u32,
}

impl Comp {
    fn add(&mut self, s: &[u8]) -> Result<(), BuildError> {
        if s.len() > 2 {
            return Err(BuildError(s.len() as u32));
        }
        self.total += s.iter().map(|&b| b as u32).sum::<u32>();
        Ok(())
    }
}

fn run(t: &Trie) -> Result<u32, BuildError> {
    let mut c = Comp { total: 0 };
    t.iter(|seq| {
        c.add(&seq)?;
        Ok(())
    })?;
    Ok(c.total)
}

fn main() {
    println!("{:?}", run(&Trie { seqs: vec![vec![1, 2], vec![3]] }));
    println!("{:?}", run(&Trie { seqs: vec![vec![1], vec![3, 4, 5]] }));
}
