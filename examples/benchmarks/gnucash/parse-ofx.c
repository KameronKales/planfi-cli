#include <libofx/libofx.h>
#include <stdio.h>
#include <stdlib.h>

static int transaction(const struct OfxTransactionData event, void *state) {
    if (!event.fi_id_valid || !event.date_posted_valid || !event.amount_valid || !event.name_valid) {
        *(int *)state = 1;
        return 1;
    }
    printf("txn\t%s\t%lld\t%.2f\t%s\n",event.fi_id,(long long)event.date_posted,event.amount,event.name);
    return 0;
}
static int statement(const struct OfxStatementData event, void *state) {
    if (!event.currency_valid || !event.ledger_balance_valid) {
        *(int *)state = 1;
        return 1;
    }
    printf("balance\t%s\t%.2f\n",event.currency,event.ledger_balance);
    return 0;
}
int main(int argc, char **argv) {
    if (argc != 2) return 2;
    int failed = 0;
    LibofxContextPtr ctx = libofx_get_new_context();
    const char *dtd = getenv("OFX_DTD_DIR");
    if (dtd) libofx_set_dtd_dir(ctx,dtd);
    ofx_set_transaction_cb(ctx,transaction,&failed);
    ofx_set_statement_cb(ctx,statement,&failed);
    int rc = libofx_proc_file(ctx, argv[1], AUTODETECT);
    libofx_free_context(ctx);
    return rc || failed;
}
