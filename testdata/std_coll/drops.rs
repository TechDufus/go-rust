use std::collections::{BTreeMap, BTreeSet, BinaryHeap, HashMap, VecDeque};

#[derive(Debug, PartialEq, Eq, PartialOrd, Ord)]
struct Noisy(i32);

impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    {
        let mut dq = VecDeque::new();
        dq.push_back(Noisy(1));
        dq.push_back(Noisy(2));
        dq.push_front(Noisy(0));
        println!("built");
    }
    println!("--");
    {
        let mut m = BTreeMap::new();
        m.insert(2, Noisy(20));
        m.insert(1, Noisy(10));
        m.insert(3, Noisy(30));
        let old = m.insert(2, Noisy(21));
        println!("replaced {}", old.as_ref().unwrap().0);
        println!("removing");
        m.remove(&3);
        println!("removed");
        let kept = m.remove(&1);
        println!("kept {}", kept.as_ref().unwrap().0);
    }
    println!("--");
    {
        let mut v = VecDeque::from(vec![Noisy(5), Noisy(6), Noisy(7)]);
        v.pop_front();
        println!("popped");
        v.clear();
        println!("cleared");
    }
    println!("--");
    {
        let mut s = BTreeSet::new();
        s.insert(Noisy(3));
        s.insert(Noisy(1));
        s.insert(Noisy(2));
        s.retain(|n| n.0 != 2);
        println!("retained");
    }
    println!("--");
    {
        let mut h = BinaryHeap::new();
        h.push(Noisy(1));
        h.push(Noisy(9));
        h.push(Noisy(4));
        let top = h.pop();
        println!("top {}", top.as_ref().unwrap().0);
    }
    println!("--");
    {
        let mut hm: HashMap<u8, Noisy> = HashMap::new();
        hm.insert(1, Noisy(100));
        hm.insert(1, Noisy(101));
        println!("inserted");
        hm.clear();
        println!("cleared map");
        hm.insert(2, Noisy(200));
    }
    println!("end");
}
