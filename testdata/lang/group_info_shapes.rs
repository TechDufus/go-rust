// regex-automata GroupInfo::new call shapes: [[None::<&str>]], iter::empty::<[_; 0]>(),
// nested iter().map(|x| x.iter().map(|y| y.as_ref())), and vec![vec![None, Some(String)]].
use std::sync::Arc;

#[derive(Debug, Default)]
struct Info {
    names: Vec<Vec<Option<Arc<str>>>>,
}

impl Info {
    fn new<P, G, N>(pattern_groups: P) -> Result<Info, String>
    where
        P: IntoIterator<Item = G>,
        G: IntoIterator<Item = Option<N>>,
        N: AsRef<str>,
    {
        let mut info = Info::default();
        for (pi, groups) in pattern_groups.into_iter().enumerate() {
            let mut it = groups.into_iter().enumerate();
            match it.next() {
                None => return Err(format!("missing {}", pi)),
                Some((_, Some(_))) => return Err(format!("first named {}", pi)),
                Some((_, None)) => {}
            }
            info.names.push(vec![None]);
            for (gi, maybe_name) in it {
                info.add(pi, gi, maybe_name);
            }
        }
        Ok(info)
    }

    fn add<N: AsRef<str>>(&mut self, pi: usize, gi: usize, maybe_name: Option<N>) {
        if let Some(name) = maybe_name {
            let name = Arc::<str>::from(name.as_ref());
            println!("add {} {} {}", pi, gi, name);
            self.names[pi].push(Some(name));
        } else {
            self.names[pi].push(None);
        }
    }
}

fn main() {
    println!("{:?}", Info::new([[None::<&str>]]));
    println!("{:?}", Info::new(core::iter::empty::<[Option<&str>; 0]>()));
    let caps: Vec<Vec<Option<Arc<str>>>> = vec![vec![None, Some(Arc::from("a")), None, Some(Arc::from("b"))]];
    println!("{:?}", Info::new(caps.iter().map(|x| x.iter().map(|y| y.as_ref()))));
    println!("{:?}", Info::new(vec![vec![Some("x")]]));
    println!("{:?}", Info::new(vec![vec![None, Some(String::from("s"))]]));
}
