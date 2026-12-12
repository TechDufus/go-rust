// flat_map over a user iterator (syn's `Iter<'a, T>` yields `&'a T`), an Option
// result (its payload), and a Vec result followed by more stages (each inner
// item reaches them).
#[derive(Debug, Clone)]
enum Pred {
    Ty(u32),
    Lt(u32),
}

struct Punct<T> {
    v: Vec<T>,
}

struct Iter<'a, T> {
    v: &'a [T],
    i: usize,
}

impl<'a, T> Iterator for Iter<'a, T> {
    type Item = &'a T;
    fn next(&mut self) -> Option<&'a T> {
        let r = self.v.get(self.i);
        self.i += 1;
        r
    }
}

impl<T> Punct<T> {
    fn iter(&self) -> Iter<'_, T> {
        Iter { v: &self.v, i: 0 }
    }
}

struct Where {
    preds: Punct<Pred>,
}

fn main() {
    let ws = vec![
        Where { preds: Punct { v: vec![Pred::Ty(1), Pred::Lt(2)] } },
        Where { preds: Punct { v: vec![] } },
        Where { preds: Punct { v: vec![Pred::Ty(3)] } },
    ];
    // A user iterator as the flat_map result: its items, in order.
    let bounds = ws
        .iter()
        .flat_map(|w| w.preds.iter())
        .filter(|p| matches!(p, Pred::Ty(_)))
        .collect::<Vec<_>>();
    println!("{:?}", bounds);
    // An Option result yields its payload.
    let firsts: Vec<u32> = ws
        .iter()
        .flat_map(|w| w.preds.v.first())
        .map(|p| match p {
            Pred::Ty(n) | Pred::Lt(n) => *n,
        })
        .collect();
    println!("{:?}", firsts);
    // A Vec result followed by more stages: each inner item reaches them.
    let lts: Vec<u32> = ws
        .iter()
        .flat_map(|w| w.preds.v.clone())
        .filter(|p| matches!(p, Pred::Lt(_)))
        .map(|p| match p {
            Pred::Ty(n) | Pred::Lt(n) => n * 10,
        })
        .collect();
    println!("{:?}", lts);
}
