// `match (left, right)` over references with enum patterns binds the payloads
// by reference (regex-automata classes_are_disjoint; `&mut` writes through).
#[derive(Clone, Debug)]
struct Bytes {
    ranges: Vec<(u8, u8)>,
}

impl Bytes {
    fn ranges(&self) -> &[(u8, u8)] {
        &self.ranges
    }
    fn intersect(&mut self, other: &Bytes) {
        self.ranges.retain(|r| other.ranges.contains(r));
    }
}

#[derive(Clone, Debug)]
enum Class {
    Bytes(Bytes),
    Other(u8),
}

fn disjoint(left: &Class, right: &Class) -> bool {
    match (left, right) {
        (Class::Bytes(left), Class::Bytes(right)) => {
            let (mut inter, other) = if left.ranges().len() <= right.ranges().len() {
                (left.clone(), right)
            } else {
                (right.clone(), left)
            };
            inter.intersect(other);
            inter.ranges().is_empty()
        }
        _ => false,
    }
}

fn bump(a: &mut Class, b: &mut Class) {
    match (a, b) {
        (Class::Other(x), Class::Other(y)) => {
            *x += 1;
            *y += 2;
        }
        (Class::Bytes(x), _) => x.ranges.push((0, 0)),
        _ => {}
    }
}

fn main() {
    let a = Class::Bytes(Bytes { ranges: vec![(1, 2), (5, 6)] });
    let b = Class::Bytes(Bytes { ranges: vec![(5, 6)] });
    let c = Class::Bytes(Bytes { ranges: vec![(9, 9), (7, 7), (8, 8)] });
    println!("{} {} {}", disjoint(&a, &b), disjoint(&a, &c), disjoint(&a, &Class::Other(1)));
    println!("{:?}", a);
    let (mut p, mut q, mut r) = (Class::Other(1), Class::Other(5), a.clone());
    bump(&mut p, &mut q);
    bump(&mut r, &mut p);
    println!("{:?} {:?} {:?}", p, q, r);
}
