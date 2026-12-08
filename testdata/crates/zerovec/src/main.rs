use zerovec::{VarZeroVec, ZeroVec};

#[zerovec::make_ule(PointULE)]
#[derive(Copy, Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
struct Point {
    x: u8,
    y: u16,
}

fn main() {
    let z: ZeroVec<u16> = ZeroVec::alloc_from_slice(&[1, 2, 513, 65535]);
    println!("{:?} {:?} {}", z.get(2), z.get(9), z.iter().map(u32::from).sum::<u32>());
    println!("{:?}", z.as_bytes());
    let m: ZeroVec<u16> = z.iter().map(|x| x.wrapping_add(1)).collect();
    println!("{:?} {}", m.to_vec(), m.len());
    let bytes: &[u8] = &[1, 0, 2, 0];
    let b: ZeroVec<u16> = ZeroVec::parse_bytes(bytes).unwrap();
    println!("{:?} {}", b.to_vec(), b.is_owned());
    let v: VarZeroVec<str> = VarZeroVec::from(&["foo", "barbaz", ""][..]);
    println!("{:?} {}", v.iter().collect::<Vec<_>>(), v.len());
    let pts: ZeroVec<Point> = ZeroVec::alloc_from_slice(&[Point { x: 1, y: 300 }, Point { x: 2, y: 4 }]);
    println!("{:?}", pts.to_vec());
}
