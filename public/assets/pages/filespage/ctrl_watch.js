import rxjs, { effect } from "../../lib/rx.js";
import { hooks } from "./model_files.js";
import { withVirtualLayer, mv as mvVL, rm as rmVL } from "./model_virtual_layer.js";

export default function() {
    effect(new rxjs.Observable((subscriber) => hooks.watch.listen((obj) => subscriber.next(obj))).pipe(
        rxjs.mergeMap(({ op, path, target }) => {
            switch (op) {
            case "rm":
                return withVirtualLayer(rxjs.of(null), rmVL(path));
            case "mv":
                return withVirtualLayer(rxjs.of(null), mvVL(path, target));
            default:
                return rxjs.EMPTY;
            }
        }),
    ));
}
