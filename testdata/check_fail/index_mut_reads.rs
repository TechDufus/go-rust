//~ E0502
use std::collections::HashMap;
fn main() {
    let mut vec = vec![1, 2, 3];
    vec[vec.len() - 1] = 123;
    let mut arr = [1, 2, 3];
    arr[arr.len() - 1] = 5;
    let n = vec.len() - 1;
    vec[n] = 4;
    let _ = vec[vec.len() - 1];
    vec[vec[0]] += 1;
    let mut m: HashMap<usize, Vec<u8>> = HashMap::new();
    m.get_mut(&m.len());
    vec[vec.len() - 1].clone_from(&7);
    let r = &mut vec[vec.len() - 1];
    *r = 1;
    // fine: the index reads a field disjoint from the indexed one
    let mut g = G { w: 2, cells: vec![0; 4] };
    g.cells[g.w + 1] = 1;
}
struct G {
    w: usize,
    cells: Vec<u8>,
}
