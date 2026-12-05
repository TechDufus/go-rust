use std::collections::{HashMap, HashSet, VecDeque};

fn bfs(adj: &HashMap<u32, Vec<u32>>, start: u32) -> Vec<(u32, u32)> {
    let mut dist: HashMap<u32, u32> = HashMap::new();
    let mut order = Vec::new();
    let mut q = VecDeque::new();
    dist.insert(start, 0);
    q.push_back(start);
    while let Some(u) = q.pop_front() {
        let d = dist[&u];
        order.push((u, d));
        if let Some(ns) = adj.get(&u) {
            for &v in ns {
                if !dist.contains_key(&v) {
                    dist.insert(v, d + 1);
                    q.push_back(v);
                }
            }
        }
    }
    order
}

fn grid_path(cells: &[&[u8; 5]; 5], start: (usize, usize), goal: (usize, usize)) -> Option<usize> {
    let h = cells.len();
    let w = cells[0].len();
    let mut seen = HashSet::new();
    let mut q = VecDeque::new();
    q.push_back((start, 0usize));
    seen.insert(start);
    while let Some(((r, c), d)) = q.pop_front() {
        if (r, c) == goal {
            return Some(d);
        }
        let dirs: [(i32, i32); 4] = [(0, 1), (1, 0), (0, -1), (-1, 0)];
        for (dr, dc) in dirs {
            let nr = r as i32 + dr;
            let nc = c as i32 + dc;
            if nr < 0 || nc < 0 || nr >= h as i32 || nc >= w as i32 {
                continue;
            }
            let p = (nr as usize, nc as usize);
            if cells[p.0][p.1] == b'#' || !seen.insert(p) {
                continue;
            }
            q.push_back((p, d + 1));
        }
    }
    None
}

fn main() {
    let edges = [(1, 2), (1, 3), (2, 4), (3, 4), (4, 5), (6, 7)];
    let mut adj: HashMap<u32, Vec<u32>> = HashMap::new();
    for (a, b) in edges {
        adj.entry(a).or_default().push(b);
        adj.entry(b).or_default().push(a);
    }
    println!("{:?}", bfs(&adj, 1));
    println!("{:?}", bfs(&adj, 6));

    let grid: [&[u8; 5]; 5] = [b"..#..", b".##.#", b"....#", b".##..", b"...#."];
    println!("{:?}", grid_path(&grid, (0, 0), (4, 4)));
    println!("{:?}", grid_path(&grid, (0, 0), (0, 4)));

    let mut dq: VecDeque<i32> = VecDeque::new();
    for i in 1..=5 {
        dq.push_back(i);
        dq.push_front(-i);
    }
    println!("{:?} len={}", dq, dq.len());
    println!("{:?} {:?}", dq.front(), dq.back());
    dq.rotate_left(3);
    println!("{:?}", dq);
    dq.rotate_right(1);
    println!("{:?}", dq);
    println!("{} {}", dq[0], dq[dq.len() - 1]);
    dq[2] = 100;
    if let Some(x) = dq.get_mut(3) {
        *x *= 2;
    }
    println!("{:?} {:?} {:?}", dq, dq.get(1), dq.get(50));
    dq.swap(0, 9);
    dq.truncate(8);
    println!("{:?}", dq);
    let v: Vec<i32> = dq.iter().map(|x| x * 2).collect();
    println!("{:?}", v);
    println!("{}", dq.contains(&100));
    dq.retain(|x| x % 2 == 0);
    println!("{:?}", dq);
    let drained: Vec<i32> = dq.drain(1..3).collect();
    println!("{:?} {:?}", drained, dq);
    dq.extend([7, 8, 9]);
    dq.insert(1, 55);
    let removed = dq.remove(2);
    println!("{:?} {:?}", dq, removed);
    dq.make_contiguous().sort();
    println!("{:?}", dq);
    let (a, b) = dq.as_slices();
    println!("{:?} {:?}", a, b);
    let total: i32 = dq.iter().sum();
    println!("{}", total);
    for x in dq.iter_mut() {
        *x += 1;
    }
    println!("{:?}", dq.iter().rev().collect::<Vec<_>>());
    let d2 = dq.clone();
    println!("{}", d2 == dq);
    let d3: VecDeque<_> = vec![1, 2, 3].into_iter().collect();
    let d4 = VecDeque::from(vec![1, 2, 3]);
    println!("{} {:?}", d3 == d4, d4);
    let v2: Vec<i32> = d4.into_iter().collect();
    println!("{:?}", v2);
    dq.clear();
    println!("{:?} {}", dq.pop_back(), dq.is_empty());
}
