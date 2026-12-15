package repository

/* outageMarking is a storage's MarkOutage, the bunorm registry's judge of its connection's failures; nil marks nothing */
type outageMarking func(error) error

func (mark outageMarking) of(resultErr *error) {
    if nil == mark {
        return
    }

    *resultErr = mark(*resultErr)
}
