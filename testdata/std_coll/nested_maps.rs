use std::collections::{BTreeMap, BTreeSet, HashMap, HashSet, VecDeque};

#[derive(Debug, Clone, PartialEq, Eq, Hash, PartialOrd, Ord)]
enum Kind {
    Fruit,
    Veg,
}

#[derive(Debug, Clone, PartialEq, Eq, Hash, PartialOrd, Ord)]
struct Key {
    kind: Kind,
    id: u32,
}

fn main() {
    let mut inv: HashMap<String, HashMap<String, u32>> = HashMap::new();
    for (shop, item, n) in [("north", "apple", 3), ("north", "pear", 4), ("south", "apple", 5), ("north", "apple", 2)] {
        *inv.entry(shop.to_string()).or_default().entry(item.to_string()).or_insert(0) += n;
    }
    let mut shops: Vec<&String> = inv.keys().collect();
    shops.sort();
    for s in shops {
        let items = &inv[s];
        let mut names: Vec<_> = items.iter().collect();
        names.sort();
        println!("{} {:?}", s, names);
    }
    println!("{}", inv["north"]["apple"]);
    inv.get_mut("south").unwrap().insert("kiwi".to_string(), 9);
    println!("{:?}", inv["south"].get("kiwi"));
    println!("{}", inv.values().map(|m| m.len()).sum::<usize>());
    let total: u32 = inv.values().flat_map(|m| m.values()).sum();
    println!("{}", total);

    let mut keyed: HashMap<Key, &str> = HashMap::new();
    keyed.insert(Key { kind: Kind::Fruit, id: 1 }, "apple");
    keyed.insert(Key { kind: Kind::Veg, id: 1 }, "kale");
    keyed.insert(Key { kind: Kind::Fruit, id: 1 }, "apricot");
    println!("{}", keyed.len());
    println!("{:?}", keyed.get(&Key { kind: Kind::Fruit, id: 1 }));
    println!("{:?}", keyed.get(&Key { kind: Kind::Veg, id: 2 }));
    let ordered: BTreeMap<_, _> = keyed.iter().map(|(k, v)| (k.clone(), *v)).collect();
    println!("{:?}", ordered);

    let mut graph: BTreeMap<u32, BTreeSet<u32>> = BTreeMap::new();
    for (a, b) in [(1, 2), (1, 3), (2, 3), (3, 1), (4, 4)] {
        graph.entry(a).or_default().insert(b);
        graph.entry(b).or_default();
    }
    println!("{:?}", graph);
    let degree: Vec<(u32, usize)> = graph.iter().map(|(k, v)| (*k, v.len())).collect();
    println!("{:?}", degree);

    let mut queues: HashMap<u8, VecDeque<&str>> = HashMap::new();
    queues.entry(1).or_default().push_back("a");
    queues.entry(1).or_default().push_back("b");
    queues.entry(2).or_default().push_front("c");
    let q1 = queues.get_mut(&1).unwrap();
    println!("{:?}", q1.pop_front());
    let mut qs: Vec<_> = queues.iter().collect();
    qs.sort();
    println!("{:?}", qs);

    let grouped: HashMap<bool, Vec<i32>> = [1, 2, 3, 4, 5, 6].iter().fold(HashMap::new(), |mut acc, &x| {
        acc.entry(x % 2 == 0).or_insert_with(Vec::new).push(x);
        acc
    });
    println!("{:?} {:?}", grouped[&true], grouped[&false]);

    let sets: Vec<HashSet<i32>> = vec![HashSet::from([1, 2, 3]), HashSet::from([2, 3, 4]), HashSet::from([3, 4, 5])];
    let common = sets.iter().skip(1).fold(sets[0].clone(), |acc, s| acc.intersection(s).copied().collect::<HashSet<i32>>());
    println!("{:?}", common);

    let mut cache: HashMap<(i32, i32), Vec<i32>> = HashMap::new();
    cache.insert((0, 1), vec![1]);
    cache.get_mut(&(0, 1)).unwrap().push(2);
    cache.entry((0, 1)).or_default().push(3);
    println!("{:?}", cache[&(0, 1)]);
    let copy = cache.clone();
    cache.get_mut(&(0, 1)).unwrap().clear();
    println!("{:?} {:?}", cache[&(0, 1)], copy[&(0, 1)]);
    println!("{}", cache == copy);
    let mut mm: BTreeMap<&str, Option<(i32, char)>> = BTreeMap::new();
    mm.insert("a", Some((1, 'x')));
    mm.insert("b", None);
    println!("{:?}", mm);
}
