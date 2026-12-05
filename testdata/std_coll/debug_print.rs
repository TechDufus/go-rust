use std::cmp::Reverse;
use std::collections::{BTreeMap, BTreeSet, BinaryHeap, HashMap, HashSet, LinkedList, VecDeque};

#[derive(Debug, Clone, PartialEq)]
struct Point {
    x: i32,
    y: i32,
}

#[derive(Debug)]
enum Shape {
    Dot(Point),
    Named { name: String, sides: u8 },
}

fn main() {
    let mut hm: HashMap<&str, i32> = HashMap::new();
    println!("{:?}", hm);
    println!("{:#?}", hm);
    hm.insert("a", 1);
    println!("{:?}", hm);
    println!("{:#?}", hm);

    let mut bm: BTreeMap<i32, Vec<&str>> = BTreeMap::new();
    bm.insert(2, vec!["x", "y"]);
    bm.insert(1, vec![]);
    println!("{:?}", bm);
    println!("{:#?}", bm);

    let hs: HashSet<u8> = HashSet::from([7]);
    println!("{:?} {:#?}", hs, hs);
    let bs: BTreeSet<&str> = ["b", "a"].into_iter().collect();
    println!("{:?}", bs);
    println!("{:#?}", bs);
    let empty: BTreeSet<i32> = BTreeSet::new();
    println!("{:?} {:#?}", empty, empty);

    let dq: VecDeque<Point> = VecDeque::from(vec![Point { x: 1, y: 2 }, Point { x: 3, y: 4 }]);
    println!("{:?}", dq);
    println!("{:#?}", dq);

    let mut ll: LinkedList<i32> = LinkedList::new();
    ll.push_back(2);
    ll.push_back(3);
    ll.push_front(1);
    println!("{:?} {:#?}", ll, ll);

    let bh: BinaryHeap<i32> = BinaryHeap::from(vec![1, 5, 2]);
    println!("{:?}", bh);
    println!("{:?}", bh.into_sorted_vec());

    let shapes: BTreeMap<u8, Shape> = BTreeMap::from([
        (2, Shape::Dot(Point { x: 0, y: -1 })),
        (1, Shape::Named { name: "tri".to_string(), sides: 3 }),
    ]);
    println!("{:?}", shapes);
    println!("{:#?}", shapes);

    let nested: HashMap<i32, BTreeMap<i32, (i32, char)>> = HashMap::from([(1, BTreeMap::from([(2, (3, 'c'))]))]);
    println!("{:?}", nested);
    println!("{:#?}", nested);

    let opt: Option<HashSet<i32>> = Some(HashSet::from([4]));
    println!("{:?}", opt);
    let tup = (BTreeSet::from([1, 2]), VecDeque::from([3]));
    println!("{:?}", tup);
    println!("{:#?}", tup);
    let rv: BTreeSet<Reverse<i32>> = [Reverse(1), Reverse(3), Reverse(2)].into_iter().collect();
    println!("{:?}", rv);
    println!("{:?}", BTreeMap::from([("k", 1.5), ("j", -0.25)]));
    println!("{:?}", BTreeMap::from([("quote\"d".to_string(), 'x')]));
    let r = &bm;
    println!("{:?} {}", r.len(), r.is_empty());
}
