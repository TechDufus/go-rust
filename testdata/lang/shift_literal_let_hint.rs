// `let bit = 1 << n;` typed by its later uses: `vec_usize[i] & bit`,
// `field |= bit` (regex-automata backtrack Visited::insert).
struct Visited {
    bitset: Vec<usize>,
    stride: usize,
}

impl Visited {
    const BLOCK_SIZE: usize = 8 * core::mem::size_of::<usize>();

    fn insert(&mut self, sid: usize, at: usize) -> bool {
        let table_index = sid * self.stride + at;
        let block_index = table_index / Visited::BLOCK_SIZE;
        let bit = table_index % Visited::BLOCK_SIZE;
        let block_with_bit = 1 << bit;
        if self.bitset[block_index] & block_with_bit != 0 {
            return false;
        }
        self.bitset[block_index] |= block_with_bit;
        true
    }
}

fn main() {
    let mut v = Visited { bitset: vec![0; 4], stride: 50 };
    println!("{}", Visited::BLOCK_SIZE);
    for (s, a) in [(0, 40), (0, 40), (1, 13), (2, 99), (1, 13), (0, 63)] {
        print!("{} ", v.insert(s, a));
    }
    println!();
    println!("{:?}", v.bitset);
    let mut m: u64 = 0;
    let sh = 45;
    let one = 1 << sh;
    m |= one;
    println!("{}", m);
}
