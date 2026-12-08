use zerotrie::ZeroTrieSimpleAscii;

fn main() {
    let t: ZeroTrieSimpleAscii<Vec<u8>> = [("abc", 1usize), ("abd", 2), ("b", 300), ("", 9)].into_iter().collect();
    for k in ["abc", "abd", "ab", "b", "", "zz"] {
        println!("{:?} {:?}", k, t.get(k));
    }
    println!("{}", t.byte_len());
    let mut all: Vec<(String, usize)> = t.iter().collect();
    all.sort();
    println!("{:?}", all);
}
