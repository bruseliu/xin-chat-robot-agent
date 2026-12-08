#ifndef ORT_BARGEIN_H
#define ORT_BARGEIN_H

#include <stdint.h>
#include <stddef.h>
#include "onnxruntime_c_api.h"

typedef struct {
    const OrtApi* api;
    OrtEnv* env;
    OrtSessionOptions* opts;
    OrtSession* session;
    OrtMemoryInfo* mem_info;
} BargeInOrtHandle;

int bargein_ort_create(
    const char* model_path,
    int intra_threads,
    BargeInOrtHandle** out_handle,
    char* err_buf,
    size_t err_buf_len
);

int bargein_ort_infer(
    BargeInOrtHandle* handle,
    const int64_t* input_ids,
    const int64_t* attention_mask,
    const int64_t* token_type_ids,
    int64_t seq_len,
    float out_logits[3],
    char* err_buf,
    size_t err_buf_len
);

void bargein_ort_destroy(BargeInOrtHandle* handle);

#endif
