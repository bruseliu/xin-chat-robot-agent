#include "ort_bargein.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static void set_err(char* err_buf, size_t err_buf_len, const char* msg) {
    if (err_buf && err_buf_len > 0) {
        snprintf(err_buf, err_buf_len, "%s", msg ? msg : "unknown onnxruntime error");
    }
}

static int check_status(const OrtApi* api, OrtStatus* st, char* err_buf, size_t err_buf_len) {
    if (st == NULL) {
        return 0;
    }
    const char* msg = api->GetErrorMessage(st);
    set_err(err_buf, err_buf_len, msg);
    api->ReleaseStatus(st);
    return -1;
}

int bargein_ort_create(
    const char* model_path,
    int intra_threads,
    BargeInOrtHandle** out_handle,
    char* err_buf,
    size_t err_buf_len
) {
    if (!model_path || !out_handle) {
        set_err(err_buf, err_buf_len, "invalid arguments");
        return -1;
    }
    const OrtApiBase* base = OrtGetApiBase();
    if (!base) {
        set_err(err_buf, err_buf_len, "OrtGetApiBase returned NULL");
        return -1;
    }
    const OrtApi* api = base->GetApi(ORT_API_VERSION);
    if (!api) {
        set_err(err_buf, err_buf_len, "GetApi returned NULL");
        return -1;
    }

    BargeInOrtHandle* h = (BargeInOrtHandle*)calloc(1, sizeof(BargeInOrtHandle));
    if (!h) {
        set_err(err_buf, err_buf_len, "calloc failed");
        return -1;
    }
    h->api = api;

    if (check_status(api, api->CreateEnv(ORT_LOGGING_LEVEL_ERROR, "bargein", &h->env), err_buf, err_buf_len) != 0) {
        bargein_ort_destroy(h);
        return -1;
    }
    if (check_status(api, api->CreateSessionOptions(&h->opts), err_buf, err_buf_len) != 0) {
        bargein_ort_destroy(h);
        return -1;
    }
    if (intra_threads <= 0) {
        intra_threads = 4;
    }
    if (check_status(api, api->SetIntraOpNumThreads(h->opts, intra_threads), err_buf, err_buf_len) != 0) {
        bargein_ort_destroy(h);
        return -1;
    }
    if (check_status(api, api->SetInterOpNumThreads(h->opts, 1), err_buf, err_buf_len) != 0) {
        bargein_ort_destroy(h);
        return -1;
    }
    if (check_status(api, api->SetSessionGraphOptimizationLevel(h->opts, ORT_ENABLE_ALL), err_buf, err_buf_len) != 0) {
        bargein_ort_destroy(h);
        return -1;
    }
    if (check_status(api, api->CreateSession(h->env, model_path, h->opts, &h->session), err_buf, err_buf_len) != 0) {
        bargein_ort_destroy(h);
        return -1;
    }
    if (check_status(api, api->CreateCpuMemoryInfo(OrtArenaAllocator, OrtMemTypeDefault, &h->mem_info), err_buf, err_buf_len) != 0) {
        bargein_ort_destroy(h);
        return -1;
    }

    *out_handle = h;
    return 0;
}

int bargein_ort_infer(
    BargeInOrtHandle* handle,
    const int64_t* input_ids,
    const int64_t* attention_mask,
    const int64_t* token_type_ids,
    int64_t seq_len,
    float out_logits[3],
    char* err_buf,
    size_t err_buf_len
) {
    if (!handle || !handle->session || !input_ids || !attention_mask || !token_type_ids || seq_len <= 0) {
        set_err(err_buf, err_buf_len, "invalid infer arguments");
        return -1;
    }
    const OrtApi* api = handle->api;
    int64_t shape[2] = {1, seq_len};
    size_t byte_len = (size_t)seq_len * sizeof(int64_t);

    OrtValue* in_tensors[3] = {NULL, NULL, NULL};
    OrtValue* out_tensors[1] = {NULL};
    int rc = -1;

    if (check_status(api, api->CreateTensorWithDataAsOrtValue(
            handle->mem_info, (void*)input_ids, byte_len, shape, 2, ONNX_TENSOR_ELEMENT_DATA_TYPE_INT64, &in_tensors[0]
        ), err_buf, err_buf_len) != 0) {
        goto cleanup;
    }
    if (check_status(api, api->CreateTensorWithDataAsOrtValue(
            handle->mem_info, (void*)attention_mask, byte_len, shape, 2, ONNX_TENSOR_ELEMENT_DATA_TYPE_INT64, &in_tensors[1]
        ), err_buf, err_buf_len) != 0) {
        goto cleanup;
    }
    if (check_status(api, api->CreateTensorWithDataAsOrtValue(
            handle->mem_info, (void*)token_type_ids, byte_len, shape, 2, ONNX_TENSOR_ELEMENT_DATA_TYPE_INT64, &in_tensors[2]
        ), err_buf, err_buf_len) != 0) {
        goto cleanup;
    }

    const char* input_names[3] = {"input_ids", "attention_mask", "token_type_ids"};
    const char* output_names[1] = {"logits"};

    if (check_status(api, api->Run(
            handle->session, NULL,
            input_names, (const OrtValue* const*)in_tensors, 3,
            output_names, 1, out_tensors
        ), err_buf, err_buf_len) != 0) {
        goto cleanup;
    }

    float* data = NULL;
    if (check_status(api, api->GetTensorMutableData(out_tensors[0], (void**)&data), err_buf, err_buf_len) != 0) {
        goto cleanup;
    }
    out_logits[0] = data[0];
    out_logits[1] = data[1];
    out_logits[2] = data[2];
    rc = 0;

cleanup:
    if (out_tensors[0]) api->ReleaseValue(out_tensors[0]);
    if (in_tensors[2]) api->ReleaseValue(in_tensors[2]);
    if (in_tensors[1]) api->ReleaseValue(in_tensors[1]);
    if (in_tensors[0]) api->ReleaseValue(in_tensors[0]);
    return rc;
}

void bargein_ort_destroy(BargeInOrtHandle* handle) {
    if (!handle) {
        return;
    }
    const OrtApi* api = handle->api;
    if (api) {
        if (handle->mem_info) api->ReleaseMemoryInfo(handle->mem_info);
        if (handle->session) api->ReleaseSession(handle->session);
        if (handle->opts) api->ReleaseSessionOptions(handle->opts);
        if (handle->env) api->ReleaseEnv(handle->env);
    }
    free(handle);
}
