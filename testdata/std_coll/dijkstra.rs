use std::cmp::Reverse;
use std::collections::{BinaryHeap, HashMap};

fn dijkstra(adj: &Vec<Vec<(usize, u64)>>, src: usize) -> Vec<Option<u64>> {
    let n = adj.len();
    let mut dist: Vec<Option<u64>> = vec![None; n];
    let mut heap: BinaryHeap<Reverse<(u64, usize)>> = BinaryHeap::new();
    dist[src] = Some(0);
    heap.push(Reverse((0, src)));
    while let Some(Reverse((d, u))) = heap.pop() {
        if let Some(best) = dist[u] {
            if d > best {
                continue;
            }
        }
        for &(v, w) in &adj[u] {
            let nd = d + w;
            let better = match dist[v] {
                None => true,
                Some(old) => nd < old,
            };
            if better {
                dist[v] = Some(nd);
                heap.push(Reverse((nd, v)));
            }
        }
    }
    dist
}

#[derive(Debug, PartialEq, Eq, PartialOrd, Ord)]
struct Task {
    priority: u32,
    name: String,
}

fn main() {
    let mut adj: Vec<Vec<(usize, u64)>> = vec![Vec::new(); 7];
    let edges = [(0, 1, 7), (0, 2, 9), (0, 5, 14), (1, 2, 10), (1, 3, 15), (2, 3, 11), (2, 5, 2), (3, 4, 6), (4, 5, 9)];
    for &(a, b, w) in edges.iter() {
        adj[a].push((b, w));
        adj[b].push((a, w));
    }
    let dist = dijkstra(&adj, 0);
    for (i, d) in dist.iter().enumerate() {
        match d {
            Some(d) => println!("{} -> {}", i, d),
            None => println!("{} -> unreachable", i),
        }
    }

    let mut heap = BinaryHeap::new();
    for x in [5, 1, 8, 3, 9, 2, 8] {
        heap.push(x);
    }
    println!("{:?}", heap.peek());
    println!("{}", heap.len());
    println!("{:?}", heap.clone().into_sorted_vec());
    let mut out = Vec::new();
    while let Some(x) = heap.pop() {
        out.push(x);
    }
    println!("{:?}", out);

    let mut tasks = BinaryHeap::new();
    tasks.push(Task { priority: 2, name: "write".to_string() });
    tasks.push(Task { priority: 5, name: "test".to_string() });
    tasks.push(Task { priority: 1, name: "idle".to_string() });
    tasks.push(Task { priority: 5, name: "deploy".to_string() });
    while let Some(t) = tasks.pop() {
        println!("{} {}", t.priority, t.name);
    }

    let mut mins: BinaryHeap<Reverse<i32>> = vec![4, 1, 7, 3].into_iter().map(Reverse).collect();
    mins.push(Reverse(0));
    print!("mins:");
    while let Some(Reverse(x)) = mins.pop() {
        print!(" {}", x);
    }
    println!();

    let mut best: HashMap<&str, BinaryHeap<u32>> = HashMap::new();
    for (name, score) in [("a", 3), ("b", 9), ("a", 10), ("b", 1), ("a", 7)] {
        best.entry(name).or_default().push(score);
    }
    let mut names: Vec<_> = best.keys().cloned().collect();
    names.sort();
    for n in names {
        println!("{} {:?}", n, best[n].peek());
    }
}
