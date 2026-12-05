use std::cmp::Ordering;
use std::collections::{BTreeMap, BTreeSet, BinaryHeap, HashSet};
use std::collections::binary_heap::PeekMut;

#[derive(Copy, Clone, Eq, PartialEq)]
struct State {
    cost: usize,
    position: usize,
}

impl Ord for State {
    fn cmp(&self, other: &Self) -> Ordering {
        other.cost.cmp(&self.cost).then_with(|| self.position.cmp(&other.position))
    }
}

impl PartialOrd for State {
    fn partial_cmp(&self, other: &Self) -> Option<Ordering> {
        Some(self.cmp(other))
    }
}

struct Edge {
    node: usize,
    cost: usize,
}

fn shortest_path(adj_list: &Vec<Vec<Edge>>, start: usize, goal: usize) -> Option<usize> {
    let mut dist: Vec<usize> = vec![1_000_000_000; adj_list.len()];
    let mut heap = BinaryHeap::new();
    dist[start] = 0;
    heap.push(State { cost: 0, position: start });
    while let Some(State { cost, position }) = heap.pop() {
        if position == goal {
            return Some(cost);
        }
        if cost > dist[position] {
            continue;
        }
        for edge in &adj_list[position] {
            let next = State { cost: cost + edge.cost, position: edge.node };
            if next.cost < dist[next.position] {
                heap.push(next);
                dist[next.position] = next.cost;
            }
        }
    }
    None
}

#[derive(Debug, PartialEq, Eq, PartialOrd, Ord, Clone, Hash)]
struct Version(u32, u32);

fn main() {
    let graph = vec![
        vec![Edge { node: 2, cost: 10 }, Edge { node: 1, cost: 1 }],
        vec![Edge { node: 3, cost: 2 }],
        vec![Edge { node: 1, cost: 1 }, Edge { node: 3, cost: 3 }, Edge { node: 4, cost: 1 }],
        vec![Edge { node: 0, cost: 7 }, Edge { node: 4, cost: 2 }],
        vec![],
    ];
    println!("{:?}", shortest_path(&graph, 0, 1));
    println!("{:?}", shortest_path(&graph, 0, 3));
    println!("{:?}", shortest_path(&graph, 3, 0));
    println!("{:?}", shortest_path(&graph, 0, 4));
    println!("{:?}", shortest_path(&graph, 4, 0));

    let mut heap = BinaryHeap::from(vec![1, 5, 2]);
    {
        let mut top = heap.peek_mut().unwrap();
        *top = 0;
    }
    println!("{:?}", heap.into_sorted_vec());
    let mut h2 = BinaryHeap::from(vec![4, 8, 6]);
    if let Some(top) = h2.peek_mut() {
        let v = PeekMut::pop(top);
        println!("popped {}", v);
    }
    println!("{:?} {}", h2.peek(), h2.len());

    let mut versions: BTreeSet<Version> = BTreeSet::new();
    versions.insert(Version(1, 2));
    versions.insert(Version(0, 9));
    versions.insert(Version(1, 0));
    println!("{:?}", versions);
    println!("{:?}", versions.range(Version(1, 0)..).next());
    let mut by_ver: BTreeMap<Version, &str> = BTreeMap::new();
    by_ver.insert(Version(2, 0), "two");
    by_ver.insert(Version(1, 5), "one-five");
    println!("{:?}", by_ver.iter().next_back());
    let hs: HashSet<Version> = versions.iter().cloned().collect();
    println!("{}", hs.contains(&Version(1, 2)));
    let sets: HashSet<BTreeSet<i32>> = [BTreeSet::from([1, 2]), BTreeSet::from([2, 1]), BTreeSet::from([3])].into_iter().collect();
    println!("{}", sets.len());
    let ordered = BTreeSet::from([BTreeSet::from([2, 3]), BTreeSet::from([1, 9]), BTreeSet::new()]);
    println!("{:?}", ordered);
}
