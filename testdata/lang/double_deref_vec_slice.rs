// `&**xs` with `xs: &Vec<T>` (a `ref` binding) is `&[T]`, so the binding can
// be re-sliced (regex-syntax lift_common_prefix); `&*v`, `&***&boxed_vec`.
#[derive(Debug, PartialEq)]
enum K {
    Lit(u8),
    Concat(Vec<u8>),
}

fn common(hs: &[K]) -> Result<Vec<u8>, usize> {
    let mut prefix = match hs[0] {
        K::Concat(ref xs) => &**xs,
        _ => return Err(0),
    };
    for h in hs.iter().skip(1) {
        let concat = match h {
            K::Concat(ref xs) => xs,
            _ => return Err(1),
        };
        let n = prefix.iter().zip(concat.iter()).take_while(|(a, b)| a == b).count();
        prefix = &prefix[..n];
    }
    Ok(prefix.to_vec())
}

fn main() {
    let a = vec![K::Concat(vec![1, 2, 3, 4]), K::Concat(vec![1, 2, 9]), K::Concat(vec![1, 2, 3])];
    println!("{:?}", common(&a));
    println!("{:?}", common(&[K::Lit(1)]));
    let v = vec![5u8, 6];
    let r = &v;
    let s: &[u8] = &**r;
    let t = &*v;
    println!("{:?} {:?} {}", s, t, K::Lit(2) == K::Lit(2));
    let b: Box<Vec<u8>> = Box::new(vec![7]);
    let bs = &***&b;
    println!("{:?}", bs);
}
